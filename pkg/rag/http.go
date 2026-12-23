package rag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTP bridges a trusted operator-selected JSON endpoint. The endpoint sees
// authorized plaintext. Never take the endpoint from an agent tool argument.
type HTTP struct {
	endpoint string
	client   *http.Client
}

func NewHTTP(endpoint string, transport http.RoundTripper) (*HTTP, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid RAG endpoint")
	}
	loopback := net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, errors.New("RAG endpoint requires HTTPS or loopback HTTP")
	}
	return &HTTP{endpoint: endpoint, client: &http.Client{Transport: transport, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (h *HTTP) Retrieve(ctx context.Context, r Request) ([]Candidate, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("RAG endpoint failed")
	}
	const limit = 128 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	var result struct {
		Candidates []Candidate `json:"candidates"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > limit || dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF || result.Candidates == nil || len(result.Candidates) > r.TopK {
		return nil, errors.New("invalid RAG response")
	}
	return result.Candidates, nil
}
