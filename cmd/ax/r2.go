package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/ablozhou/astarex/pkg/store"
	"github.com/ablozhou/astarex/pkg/uri"
)

const r2PoolID = "r2-primary"

type homeConfig struct {
	uri.Config
	R2 *r2Target `json:"r2,omitempty"`
}

// Only the bucket identity is durable. Read credentials anew on every invocation.
type r2Target struct {
	AccountID    string `json:"account_id"`
	Bucket       string `json:"bucket"`
	Jurisdiction string `json:"jurisdiction,omitempty"`
}

var r2AccountPattern = regexp.MustCompile("^[a-f0-9]{32}$")
var r2BucketPattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$")

func (t *r2Target) flags(fs *flag.FlagSet, prefix string) {
	fs.StringVar(&t.AccountID, prefix+"account-id", "", "Cloudflare account ID (or ASTAREX_R2_ACCOUNT_ID)")
	fs.StringVar(&t.Bucket, prefix+"bucket", "", "Existing private R2 Standard bucket")
	fs.StringVar(&t.Jurisdiction, prefix+"jurisdiction", "", "R2 jurisdiction (default global, eu or fedramp)")
}

func (t r2Target) credentials() (fabric.PoolCredential, error) {
	if !r2AccountPattern.MatchString(t.AccountID) {
		return fabric.PoolCredential{}, errors.New("R2 requires a 32-digit hexadecimal Cloudflare account ID (ASTAREX_R2_ACCOUNT_ID)")
	}
	if !r2BucketPattern.MatchString(t.Bucket) {
		return fabric.PoolCredential{}, errors.New("invalid R2 bucket name (use 3-63 lowercase letters, numbers or internal hyphens)")
	}
	host := t.AccountID
	switch t.Jurisdiction {
	case "":
	case "eu", "fedramp":
		host += "." + t.Jurisdiction
	default:
		return fabric.PoolCredential{}, errors.New("invalid R2 jurisdiction (omit for global, or use eu or fedramp)")
	}
	cred := fabric.PoolCredential{
		Endpoint:     "https://" + host + ".r2.cloudflarestorage.com/" + t.Bucket,
		AccessKey:    os.Getenv("ASTAREX_R2_ACCESS_KEY_ID"),
		SecretKey:    os.Getenv("ASTAREX_R2_SECRET_ACCESS_KEY"),
		SessionToken: os.Getenv("ASTAREX_R2_SESSION_TOKEN"),
	}
	if cred.AccessKey == "" || cred.SecretKey == "" || strings.ContainsAny(cred.AccessKey+cred.SecretKey+cred.SessionToken, " \t\r\n") {
		return fabric.PoolCredential{}, errors.New("set ASTAREX_R2_ACCESS_KEY_ID and ASTAREX_R2_SECRET_ACCESS_KEY to R2 S3 credentials without whitespace")
	}
	return cred, nil
}

func cmdR2(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "check" {
		return errors.New("usage: ax r2 check --bucket NAME [--account-id ID] [--jurisdiction eu|fedramp]")
	}
	var target r2Target
	fs := flag.NewFlagSet("r2 check", flag.ContinueOnError)
	target.flags(fs, "")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected r2 check arguments")
	}
	if _, err := target.check(ctx, ""); err != nil {
		return err
	}
	fmt.Println("R2 check passed (conditional writes, ETag, range read, list and cleanup).")
	return nil
}

// Check the endpoint before creating any local keys or publishing a new root.
func (t *r2Target) check(ctx context.Context, user string) (string, error) {
	if t.AccountID == "" {
		t.AccountID = os.Getenv("ASTAREX_R2_ACCOUNT_ID")
	}
	t.AccountID = strings.ToLower(t.AccountID)
	cred, err := t.credentials()
	if err != nil {
		return "", err
	}
	s, err := store.NewS3Adapter(store.S3Config{
		Endpoint: cred.Endpoint, Region: "auto", AccessKey: cred.AccessKey,
		SecretKey: cred.SecretKey, SessionToken: cred.SessionToken,
	})
	if err != nil {
		return "", err
	}
	if user != "" {
		key := "index/" + starmap.ComputeUserHash(strings.ToLower(user)) + "/root.json"
		if _, err := s.HeadChunk(ctx, key); err == nil {
			return "", errors.New("R2 account root already exists for this user; restore the original local home or choose another bucket or user")
		} else if !errors.Is(err, store.ErrNotFound) {
			return "", fmt.Errorf("R2 account lookup: %w", err)
		}
	}
	if err = probeR2(ctx, s); err != nil {
		return "", fmt.Errorf("R2 check failed (verify the bucket, jurisdiction and Object Read & Write permission): %w", err)
	}
	return cred.Endpoint, nil
}

func probeR2(ctx context.Context, s *store.S3Adapter) (err error) {
	key := "astarex-probe/" + rand.Text()
	etag, err := s.PutIfAbsent(ctx, key, strings.NewReader("one"), 3)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if e := s.DeleteChunk(cleanup, key); e != nil {
			err = errors.Join(err, fmt.Errorf("could not clean up %s: %w", key, e))
		}
	}()
	if etag == "" {
		return errors.New("missing ETag")
	}
	if _, e := s.PutIfAbsent(ctx, key, strings.NewReader("two"), 3); !errors.Is(e, store.ErrAlreadyExists) {
		return fmt.Errorf("expected duplicate create rejection, got %v", e)
	}
	next, err := s.PutIfMatch(ctx, key, etag, strings.NewReader("two"), 3)
	if err != nil {
		return err
	}
	if next == "" || next == etag {
		return errors.New("expected a new ETag after replacing the probe")
	}
	if _, e := s.PutIfMatch(ctx, key, etag, strings.NewReader("old"), 3); !errors.Is(e, store.ErrPreconditionFailed) {
		return fmt.Errorf("expected stale ETag rejection, got %v", e)
	}
	rc, err := s.GetRange(ctx, key, 1, 2)
	if err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(rc, 3))
	rc.Close()
	if err != nil {
		return err
	}
	if string(b) != "wo" {
		return errors.New("invalid R2 range read")
	}
	keys, err := s.ListPrefix(ctx, key)
	if err != nil {
		return err
	}
	if len(keys) != 1 || keys[0] != key {
		return errors.New("R2 list did not return the probe")
	}
	return nil
}
