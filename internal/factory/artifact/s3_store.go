package artifact

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// S3Config configures the pure-Go AWS SigV4 S3BlobStore (F20 HA).
type S3Config struct {
	Bucket    string
	Region    string
	Endpoint  string // optional; for MinIO/R2/S3-compatible endpoints
	Prefix    string // default "artifacts/"
	AccessKey string
	SecretKey string
	// SessionToken goes with temporary credentials (AWS roles, SSO).
	SessionToken string
	PathStyle    bool
	Client       *http.Client
	Now          func() time.Time
}

// S3BlobStore implements BlobStore over S3-compatible object storage using
// stdlib-only AWS Signature Version 4 (zero external SDK dependency).
type S3BlobStore struct {
	cfg S3Config
}

// NewS3BlobStoreFromEnv constructs an S3BlobStore when AEGIS_ARTIFACT_S3_BUCKET
// is configured. Returns (nil, nil) when unset so callers fall back to LocalBlobStore.
func NewS3BlobStoreFromEnv() (*S3BlobStore, error) {
	bucket := strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_S3_BUCKET"))
	if bucket == "" {
		return nil, nil
	}
	region := strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_S3_REGION"))
	if region == "" {
		region = "us-east-1"
	}
	prefix := strings.Trim(strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_S3_PREFIX")), "/")
	if prefix == "" {
		prefix = "artifacts"
	}
	ak := strings.TrimSpace(os.Getenv("AWS_ACCESS_KEY_ID"))
	sk := strings.TrimSpace(os.Getenv("AWS_SECRET_ACCESS_KEY"))
	if ak == "" || sk == "" {
		return nil, errors.New("artifact/s3: AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are required when AEGIS_ARTIFACT_S3_BUCKET is set")
	}
	return NewS3BlobStore(S3Config{
		Bucket:       bucket,
		Region:       region,
		Endpoint:     strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_S3_ENDPOINT")),
		Prefix:       prefix,
		AccessKey:    ak,
		SecretKey:    sk,
		SessionToken: strings.TrimSpace(os.Getenv("AWS_SESSION_TOKEN")),
		PathStyle:    os.Getenv("AEGIS_ARTIFACT_S3_PATH_STYLE") == "1" || os.Getenv("AEGIS_ARTIFACT_S3_ENDPOINT") != "",
	})
}

func NewS3BlobStore(cfg S3Config) (*S3BlobStore, error) {
	if strings.TrimSpace(cfg.Bucket) == "" {
		return nil, errors.New("artifact/s3: bucket is required")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "artifacts"
	}
	cfg.Prefix = strings.Trim(cfg.Prefix, "/")
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 5 * time.Minute} // covers the body too, up to 50 MiB
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &S3BlobStore{cfg: cfg}, nil
}

func (s *S3BlobStore) objectKey(sha string) (string, error) {
	if len(sha) != 64 || !isLowerHex(sha) {
		return "", errors.New("artifact.invalid_sha256")
	}
	return s.cfg.Prefix + "/" + sha[:2] + "/" + sha[2:4] + "/" + sha, nil
}

func (s *S3BlobStore) objectURL(key string) (string, error) {
	ep := s.cfg.Endpoint
	if ep == "" {
		if s.cfg.PathStyle {
			ep = "https://s3." + s.cfg.Region + ".amazonaws.com"
		} else {
			ep = "https://" + s.cfg.Bucket + ".s3." + s.cfg.Region + ".amazonaws.com"
		}
	}
	u, err := url.Parse(strings.TrimRight(ep, "/"))
	if err != nil {
		return "", err
	}
	basePath := strings.TrimRight(u.Path, "/")
	if s.cfg.PathStyle {
		u.Path = basePath + "/" + s.cfg.Bucket + "/" + key
	} else {
		u.Path = basePath + "/" + key
	}
	return u.String(), nil
}

func hmacSHA256(key []byte, msg string) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write([]byte(msg))
	return m.Sum(nil)
}

func (s *S3BlobStore) signRequest(req *http.Request, payloadHash string) {
	now := s.cfg.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("Host", req.URL.Host)

	headerNames := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	if s.cfg.SessionToken != "" {
		req.Header.Set("x-amz-security-token", s.cfg.SessionToken)
		headerNames = append(headerNames, "x-amz-security-token")
	}
	sort.Strings(headerNames)
	var canonHeaders strings.Builder
	for _, h := range headerNames {
		val := req.Header.Get(h)
		if h == "host" {
			val = req.URL.Host
		}
		canonHeaders.WriteString(h)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(strings.TrimSpace(val))
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(headerNames, ";")
	canonReq := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	scope := dateStamp + "/" + s.cfg.Region + "/s3/aws4_request"
	canonHash := sha256.Sum256([]byte(canonReq))
	strToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(canonHash[:])

	kDate := hmacSHA256([]byte("AWS4"+s.cfg.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, strToSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.cfg.AccessKey, scope, signedHeaders, sig,
	))
}

func (s *S3BlobStore) Put(ctx context.Context, sha string, data []byte) error {
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if actual != sha {
		return errors.New("artifact.sha256_mismatch")
	}
	key, err := s.objectKey(sha)
	if err != nil {
		return err
	}
	rawURL, err := s.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, rawURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(data))
	s.signRequest(req, actual)
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		return fmt.Errorf("artifact/s3: put: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("artifact/s3: put http %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

func (s *S3BlobStore) Get(ctx context.Context, sha string) (io.ReadCloser, error) {
	key, err := s.objectKey(sha)
	if err != nil {
		return nil, err
	}
	rawURL, err := s.objectURL(key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	emptyHash := sha256.Sum256(nil)
	s.signRequest(req, hex.EncodeToString(emptyHash[:]))
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("artifact/s3: get: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("artifact/s3: get http %d: %s", resp.StatusCode, string(body))
	}
	return resp.Body, nil
}

func (s *S3BlobStore) Delete(ctx context.Context, sha string) error {
	key, err := s.objectKey(sha)
	if err != nil {
		return err
	}
	rawURL, err := s.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, rawURL, nil)
	if err != nil {
		return err
	}
	emptyHash := sha256.Sum256(nil)
	s.signRequest(req, hex.EncodeToString(emptyHash[:]))
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		return fmt.Errorf("artifact/s3: delete: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("artifact/s3: delete http %d: %s", resp.StatusCode, string(body))
}
