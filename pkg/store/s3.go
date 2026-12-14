package store

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// S3Config configures an S3-compatible ChunkStoreSPI & RootStore.
type S3Config struct {
	SessionToken string
	Endpoint     string // e.g. "https://<account>.r2.cloudflarestorage.com/ax-hot"
	Region       string // e.g. "auto" or "us-west-2"
	AccessKey    string
	SecretKey    string
	HTTPClient   *http.Client
}

// S3Adapter implements RootStore and PrefixLister over S3-compatible HTTP endpoints.
type S3Adapter struct {
	sessionToken string
	baseURL      *url.URL
	region       string
	accessKey    string
	secretKey    string
	client       *http.Client
}

// NewS3Adapter creates a new S3Adapter.
func NewS3Adapter(cfg S3Config) (*S3Adapter, error) {
	u, err := url.Parse(strings.TrimRight(cfg.Endpoint, "/"))
	if err != nil {
		return nil, fmt.Errorf("store/s3: invalid endpoint: %w", err)
	}
	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	if (cfg.AccessKey == "") != (cfg.SecretKey == "") || cfg.SessionToken != "" && cfg.AccessKey == "" {
		return nil, fmt.Errorf("store/s3: incomplete credentials")
	}
	if cfg.SessionToken != "" && u.Scheme != "https" && u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
		return nil, fmt.Errorf("store/s3: session credentials require HTTPS")
	}
	safeClient := *client
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &S3Adapter{
		sessionToken: cfg.SessionToken,
		baseURL:      u,
		region:       region,
		accessKey:    cfg.AccessKey,
		secretKey:    cfg.SecretKey,
		client:       &safeClient,
	}, nil
}

func (s *S3Adapter) objectURL(key string) string {
	cleanKey := strings.TrimPrefix(key, "/")
	return s.baseURL.String() + "/" + cleanKey
}

func (s *S3Adapter) PutChunk(ctx context.Context, key string, r io.Reader, size int64) (string, error) {
	return s.putWithHeaders(ctx, key, r, nil)
}

func (s *S3Adapter) PutIfAbsent(ctx context.Context, key string, r io.Reader, size int64) (string, error) {
	return s.putWithHeaders(ctx, key, r, map[string]string{
		"If-None-Match": "*",
	})
}

func (s *S3Adapter) PutIfMatch(ctx context.Context, key string, expectedETag string, r io.Reader, size int64) (string, error) {
	if expectedETag == "" || strings.ContainsAny(expectedETag, "\"\r\n") {
		return "", fmt.Errorf("store/s3: invalid ETag")
	}
	return s.putWithHeaders(ctx, key, r, map[string]string{
		"If-Match": "\"" + expectedETag + "\"",
	})
}

func (s *S3Adapter) putWithHeaders(ctx context.Context, key string, r io.Reader, extra map[string]string) (string, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(key), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.ContentLength = int64(len(body))
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	s.signRequest(req, body)

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		_, _ = io.Copy(io.Discard, resp.Body)
		return strings.Trim(resp.Header.Get("ETag"), "\""), nil
	case http.StatusPreconditionFailed:
		_, _ = io.Copy(io.Discard, resp.Body)
		if extra["If-None-Match"] == "*" {
			return "", ErrAlreadyExists
		}
		return "", ErrPreconditionFailed
	case http.StatusConflict:
		_, _ = io.Copy(io.Discard, resp.Body)
		if extra["If-Match"] != "" {
			return "", ErrPreconditionFailed
		}
		return "", ErrAlreadyExists
	default:
		detail := readS3ErrorDetail(resp.Body)
		if detail != "" {
			return "", fmt.Errorf("store/s3: PUT %s failed with status %d (%s)", key, resp.StatusCode, detail)
		}
		return "", fmt.Errorf("store/s3: PUT %s failed with status %d", key, resp.StatusCode)
	}
}

type s3ErrorXML struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func readS3ErrorDetail(r io.Reader) string {
	b, err := io.ReadAll(io.LimitReader(r, 4096))
	if err != nil || len(b) == 0 {
		return ""
	}
	var e s3ErrorXML
	if err := xml.Unmarshal(b, &e); err == nil && (e.Code != "" || e.Message != "") {
		if e.Message != "" {
			return e.Code + ": " + e.Message
		}
		return e.Code
	}
	return strings.TrimSpace(string(b))
}

func (s *S3Adapter) GetChunk(ctx context.Context, key string) (io.ReadCloser, ChunkMeta, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(key), nil)
	if err != nil {
		return nil, ChunkMeta{}, err
	}
	s.signRequest(req, nil)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, ChunkMeta{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, ChunkMeta{}, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, ChunkMeta{}, fmt.Errorf("store/s3: GET %s status %d", key, resp.StatusCode)
	}
	meta := ChunkMeta{
		CID:  key,
		Size: resp.ContentLength,
		ETag: strings.Trim(resp.Header.Get("ETag"), "\""),
	}
	return resp.Body, meta, nil
}

func (s *S3Adapter) GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if offset < 0 || length <= 0 || offset > (1<<63-1)-(length-1) {
		return nil, fmt.Errorf("store/s3: invalid range offset=%d length=%d", offset, length)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(key), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
	s.signRequest(req, nil)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("store/s3: GET range %s status %d", key, resp.StatusCode)
	}
	expected := fmt.Sprintf("bytes %d-%d/", offset, offset+length-1)
	total, ok := strings.CutPrefix(resp.Header.Get("Content-Range"), expected)
	n, parseErr := strconv.ParseInt(total, 10, 64)
	if !ok || parseErr != nil || n <= offset+length-1 || (resp.ContentLength >= 0 && resp.ContentLength != length) {
		resp.Body.Close()
		return nil, fmt.Errorf("store/s3: invalid range response for %s", key)
	}
	return resp.Body, nil
}

func (s *S3Adapter) DeleteChunk(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.objectURL(key), nil)
	if err != nil {
		return err
	}
	s.signRequest(req, nil)

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
		return nil
	}
	return fmt.Errorf("store/s3: DELETE %s status %d", key, resp.StatusCode)
}

func (s *S3Adapter) HeadChunk(ctx context.Context, key string) (ChunkMeta, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, s.objectURL(key), nil)
	if err != nil {
		return ChunkMeta{}, err
	}
	s.signRequest(req, nil)

	resp, err := s.client.Do(req)
	if err != nil {
		return ChunkMeta{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ChunkMeta{}, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return ChunkMeta{}, fmt.Errorf("store/s3: HEAD %s status %d", key, resp.StatusCode)
	}
	size := resp.ContentLength
	if size < 0 {
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			if parsed, err := strconv.ParseInt(cl, 10, 64); err == nil {
				size = parsed
			}
		}
	}
	return ChunkMeta{
		CID:  key,
		Size: size,
		ETag: strings.Trim(resp.Header.Get("ETag"), "\""),
	}, nil
}

type listBucketResult struct {
	Contents []struct {
		Key string `xml:"Key"`
	} `xml:"Contents"`
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
}

func (s *S3Adapter) ListPrefix(ctx context.Context, prefix string) ([]string, error) {
	cleanPref := strings.TrimPrefix(prefix, "/")
	var keys []string
	token := ""
	seen := make(map[string]bool)
	for {
		q := url.Values{}
		q.Set("list-type", "2")
		q.Set("prefix", cleanPref)
		if token != "" {
			q.Set("continuation-token", token)
		}
		listURL := s.baseURL.String() + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
		if err != nil {
			return nil, err
		}
		s.signRequest(req, nil)

		resp, err := s.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("store/s3: ListPrefix %s status %d", prefix, resp.StatusCode)
		}

		var res listBucketResult
		if err := xml.Unmarshal(body, &res); err != nil {
			return nil, err
		}
		for _, c := range res.Contents {
			keys = append(keys, c.Key)
		}
		if !res.IsTruncated {
			break
		}
		if res.NextContinuationToken == "" || seen[res.NextContinuationToken] {
			return nil, fmt.Errorf("store/s3: invalid continuation token")
		}
		seen[res.NextContinuationToken] = true
		token = res.NextContinuationToken
	}
	sort.Strings(keys)
	return keys, nil
}

func (s *S3Adapter) signRequest(req *http.Request, payload []byte) {
	if s.accessKey == "" || s.secretKey == "" {
		return
	}
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	payloadHash := sha256Hex(payload)
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("Host", req.URL.Host)

	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n",
		req.URL.Host, payloadHash, amzDate)

	if s.sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", s.sessionToken)
		signedHeaders += ";x-amz-security-token"
		canonicalHeaders += "x-amz-security-token:" + s.sessionToken + "\n"
	}
	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := strings.ReplaceAll(req.URL.Query().Encode(), "+", "%20")
	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.accessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}
