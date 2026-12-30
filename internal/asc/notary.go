package asc

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const (
	// NotaryBaseURL is the Apple Notary API base URL.
	NotaryBaseURL = "https://appstoreconnect.apple.com"
	// notarySubmissionsPath is the submissions endpoint path.
	notarySubmissionsPath = "/notary/v2/submissions"
	// notaryLogMaxBytes bounds a developer log held in memory.
	notaryLogMaxBytes = 64 << 20
	// notaryS3Region is the AWS region for the notary S3 bucket.
	notaryS3Region = "us-west-2"
	// notaryS3MaxSingleUploadBytes is the max size for a single PutObject upload.
	notaryS3MaxSingleUploadBytes = 5 * 1024 * 1024 * 1024
	// notaryS3MinPartSizeBytes is the minimum part size for multipart uploads.
	notaryS3MinPartSizeBytes = 5 * 1024 * 1024
	// notaryS3DefaultPartSizeBytes is the default part size for multipart uploads.
	notaryS3DefaultPartSizeBytes = 16 * 1024 * 1024
	// notaryS3MaxParts is the maximum number of parts allowed in a multipart upload.
	notaryS3MaxParts = 10000
)

// NotarySubmissionStatus represents the status of a notarization submission.
type NotarySubmissionStatus string

const (
	NotaryStatusAccepted   NotarySubmissionStatus = "Accepted"
	NotaryStatusInProgress NotarySubmissionStatus = "In Progress"
	NotaryStatusInvalid    NotarySubmissionStatus = "Invalid"
	NotaryStatusRejected   NotarySubmissionStatus = "Rejected"
)

// NotarySubmissionRequest is the request body for submitting software for notarization.
type NotarySubmissionRequest struct {
	Sha256         string `json:"sha256"`
	SubmissionName string `json:"submissionName"`
}

// NotarySubmissionResponseAttributes contains S3 upload credentials returned by the submit endpoint.
type NotarySubmissionResponseAttributes struct {
	AwsAccessKeyID     string `json:"awsAccessKeyId"`
	AwsSecretAccessKey string `json:"awsSecretAccessKey"`
	AwsSessionToken    string `json:"awsSessionToken"`
	Bucket             string `json:"bucket"`
	Object             string `json:"object"`
}

// NotarySubmissionResponseData is the data portion of a submit response.
type NotarySubmissionResponseData struct {
	Type       string                             `json:"type"`
	ID         string                             `json:"id"`
	Attributes NotarySubmissionResponseAttributes `json:"attributes"`
}

// NotarySubmissionResponse is the response from the submit endpoint.
type NotarySubmissionResponse struct {
	Data NotarySubmissionResponseData `json:"data"`
}

// NotarySubmissionStatusAttributes describes a submission's current state.
type NotarySubmissionStatusAttributes struct {
	Status      NotarySubmissionStatus `json:"status"`
	Name        string                 `json:"name"`
	CreatedDate string                 `json:"createdDate"`
}

// NotarySubmissionStatusData is the data portion of a status response.
type NotarySubmissionStatusData struct {
	ID         string                           `json:"id"`
	Type       string                           `json:"type"`
	Attributes NotarySubmissionStatusAttributes `json:"attributes"`
}

// NotarySubmissionStatusResponse is the response from the status endpoint.
type NotarySubmissionStatusResponse struct {
	Data NotarySubmissionStatusData `json:"data"`
}

// NotarySubmissionsListResponse is the response from the list submissions endpoint.
type NotarySubmissionsListResponse struct {
	Data []NotarySubmissionStatusData `json:"data"`
}

// NotarySubmissionLogsAttributes contains the developer log URL.
type NotarySubmissionLogsAttributes struct {
	DeveloperLogURL string `json:"developerLogUrl"`
}

// NotarySubmissionLogsData is the data portion of a logs response.
type NotarySubmissionLogsData struct {
	ID         string                         `json:"id"`
	Type       string                         `json:"type"`
	Attributes NotarySubmissionLogsAttributes `json:"attributes"`
}

// NotarySubmissionLogsResponse is the response from the logs endpoint.
type NotarySubmissionLogsResponse struct {
	Data NotarySubmissionLogsData `json:"data"`
}

// S3Credentials holds the temporary AWS credentials for uploading to S3.
type S3Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Bucket          string
	Object          string
}

// GenerateNotaryJWT generates a JWT for the Notary API.
// It is identical to GenerateJWT but includes the "scope" claim required by the Notary API.
func GenerateNotaryJWT(keyID, issuerID string, privateKey any) (string, error) {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return "", ErrMissingKeyID
	}
	issuerID = strings.TrimSpace(issuerID)

	now := time.Now()
	claims := jwt.MapClaims{
		"aud":   "appstoreconnect-v1",
		"iat":   jwt.NewNumericDate(now.Add(-jwtIssuedAtSkew)),
		"exp":   jwt.NewNumericDate(now.Add(tokenLifetime)),
		"scope": []string{"/notary/v2"},
	}
	if issuerID == "" {
		claims["sub"] = "user"
	} else {
		claims["iss"] = issuerID
	}

	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["kid"] = keyID

	signedToken, err := token.SignedString(privateKey)
	if err != nil {
		return "", fmt.Errorf("failed to sign notary token: %w", err)
	}

	return signedToken, nil
}

// SetNotaryBaseURL overrides the Notary API base URL (for testing).
func (c *Client) SetNotaryBaseURL(url string) {
	c.notaryBaseURL = url
}

// resolveNotaryBaseURL returns the effective Notary base URL.
func (c *Client) resolveNotaryBaseURL() string {
	if c.notaryBaseURL != "" {
		return c.notaryBaseURL
	}
	return NotaryBaseURL
}

// newNotaryRequest creates a new HTTP request targeting the Notary API.
func (c *Client) newNotaryRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	if c.enterprise {
		return nil, fmt.Errorf("notarization: %w", ErrEnterpriseProgramAPIUnsupported)
	}
	if err := validateAPIPath(path); err != nil {
		return nil, err
	}
	if c.bearer != nil {
		// A notary token has its own scope; only the private key can sign one.
		return nil, ErrNotaryNeedsPrivateKey
	}

	token, err := GenerateNotaryJWT(c.keyID, c.issuerID, c.privateKey)
	if err != nil {
		return nil, fmt.Errorf("failed to generate notary JWT: %w", err)
	}

	url := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		url = c.resolveNotaryBaseURL() + path
	}
	if err := readonly.Check(ctx, method, readonly.Target(url)); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	return req, nil
}

// doNotary performs an HTTP request against the Notary API. Reads are retried
// on transient statuses; submissions are sent once.
func (c *Client) doNotary(ctx context.Context, method, path string, body io.Reader) ([]byte, error) {
	ctx, cancel := ApplyRequestTimeout(ctx)
	defer cancel()
	return RetryIdempotent(ctx, method, func() ([]byte, error) {
		return c.doNotaryOnce(ctx, method, path, body)
	})
}

func (c *Client) doNotaryOnce(ctx context.Context, method, path string, body io.Reader) ([]byte, error) {
	req, err := c.newNotaryRequest(ctx, method, path, body)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		requestErr := fmt.Errorf("notary request failed: %w", err)
		if isTransientTransportError(err) {
			return nil, &RetryableError{Err: requestErr}
		}
		return nil, requestErr
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := readErrorBody(resp.Body)
		statusErr := ParseErrorWithStatus(respBody, resp.StatusCode)
		if statusErr == nil {
			statusErr = fmt.Errorf("notary API request failed with status %d", resp.StatusCode)
		}
		if isRetryableHTTPStatus(resp.StatusCode) {
			return nil, &RetryableError{Err: statusErr, RetryAfter: parseRetryAfterHeader(resp.Header.Get("Retry-After"))}
		}
		return nil, statusErr
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		if isTransientTransportError(err) {
			return nil, &RetryableError{Err: err}
		}
		return nil, err
	}
	return data, nil
}

// SubmitNotarization creates a new notarization submission.
func (c *Client) SubmitNotarization(ctx context.Context, sha256Hash, submissionName string) (*NotarySubmissionResponse, error) {
	sha256Hash = strings.TrimSpace(sha256Hash)
	submissionName = strings.TrimSpace(submissionName)
	if sha256Hash == "" {
		return nil, fmt.Errorf("sha256 hash is required")
	}
	if submissionName == "" {
		return nil, fmt.Errorf("submission name is required")
	}
	normalizedHash, err := validateNotarySHA256(sha256Hash)
	if err != nil {
		return nil, err
	}

	payload := NotarySubmissionRequest{
		Sha256:         normalizedHash,
		SubmissionName: submissionName,
	}

	body, err := BuildRequestBody(payload)
	if err != nil {
		return nil, err
	}

	data, err := c.doNotary(ctx, "POST", notarySubmissionsPath, body)
	if err != nil {
		return nil, fmt.Errorf("submit notarization: %w", err)
	}

	var response NotarySubmissionResponse
	if err := decodeWriteResponseInto(data, "failed to parse submission response", &response); err != nil {
		return nil, err
	}

	return &response, nil
}

// GetNotarizationStatus retrieves the status of a notarization submission.
func (c *Client) GetNotarizationStatus(ctx context.Context, submissionID string) (*NotarySubmissionStatusResponse, error) {
	return c.getNotarizationStatus(ctx, submissionID, c.doNotary)
}

// PollNotarizationStatus sends one status request for a caller that owns
// retry timing. A transient failure is returned as a *RetryableError that
// keeps any Retry-After.
func (c *Client) PollNotarizationStatus(ctx context.Context, submissionID string) (*NotarySubmissionStatusResponse, error) {
	return c.getNotarizationStatus(ctx, submissionID, c.doNotaryOnce)
}

func (c *Client) getNotarizationStatus(ctx context.Context, submissionID string, do func(context.Context, string, string, io.Reader) ([]byte, error)) (*NotarySubmissionStatusResponse, error) {
	var err error
	submissionID, err = validateNotarySubmissionID(submissionID)
	if err != nil {
		return nil, err
	}

	path := fmt.Sprintf("%s/%s", notarySubmissionsPath, submissionID)
	data, err := do(ctx, "GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("get notarization status: %w", err)
	}

	var response NotarySubmissionStatusResponse
	if err := decodeJSONInto(data, "failed to parse status response", &response); err != nil {
		return nil, err
	}

	return &response, nil
}

// GetNotarizationLogs retrieves the developer log URL for a notarization submission.
func (c *Client) GetNotarizationLogs(ctx context.Context, submissionID string) (*NotarySubmissionLogsResponse, error) {
	var err error
	submissionID, err = validateNotarySubmissionID(submissionID)
	if err != nil {
		return nil, err
	}

	path := fmt.Sprintf("%s/%s/logs", notarySubmissionsPath, submissionID)
	data, err := c.doNotary(ctx, "GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("get notarization logs: %w", err)
	}

	var response NotarySubmissionLogsResponse
	if err := decodeJSONInto(data, "failed to parse logs response", &response); err != nil {
		return nil, err
	}

	return &response, nil
}

// DownloadNotarizationLog fetches the developer log JSON from the presigned URL
// in a logs response. The request carries no credentials and follows no
// redirects.
func (c *Client) DownloadNotarizationLog(ctx context.Context, logURL string) ([]byte, error) {
	if err := validateNotaryLogURL(logURL); err != nil {
		return nil, fmt.Errorf("notarization log download: %w", err)
	}

	resp, err := c.doStreamNoAuth(ctx, logURL, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, notaryLogMaxBytes+1))
	if err != nil {
		return nil, newSanitizedNoAuthStreamError("notarization log download", logURL, err)
	}
	if len(data) > notaryLogMaxBytes {
		return nil, fmt.Errorf("notarization log download: log exceeds the %d-byte limit", notaryLogMaxBytes)
	}
	if !json.Valid(data) {
		return nil, errors.New("notarization log download: response is not valid JSON")
	}
	return data, nil
}

// validateNotaryLogURL requires HTTPS on an Apple host, or a signed URL on an
// AWS host. Its errors never include the URL's query, which is a capability.
func validateNotaryLogURL(logURL string) error {
	if strings.TrimSpace(logURL) == "" {
		return errors.New("empty developer log URL")
	}
	parsedURL, err := url.Parse(logURL)
	if err != nil {
		// url.Error repeats the whole URL, so the cause is dropped.
		return errors.New("invalid developer log URL")
	}
	if parsedURL.Scheme != "https" {
		return fmt.Errorf("rejected developer log URL with insecure scheme %q (expected https)", parsedURL.Scheme)
	}
	host := strings.ToLower(parsedURL.Hostname())
	if parsedURL.User != nil {
		return fmt.Errorf("rejected developer log URL for host %q with embedded credentials", host)
	}
	if port := parsedURL.Port(); port != "" && port != "443" {
		return fmt.Errorf("rejected developer log URL for host %q on port %q", host, port)
	}
	if isAllowedAnalyticsHost(host) {
		return nil
	}
	if isAllowedNotaryLogAWSHost(host) {
		if !hasSignedQuery(parsedURL.Query()) {
			return fmt.Errorf("rejected developer log URL from AWS host %q without signed query", host)
		}
		return nil
	}
	return fmt.Errorf("rejected developer log URL from untrusted host %q", host)
}

func isAllowedNotaryLogAWSHost(host string) bool {
	for _, allowed := range []string{"amazonaws.com", "cloudfront.net"} {
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

// ListNotarizations retrieves previous notarization submissions.
func (c *Client) ListNotarizations(ctx context.Context) (*NotarySubmissionsListResponse, error) {
	data, err := c.doNotary(ctx, "GET", notarySubmissionsPath, nil)
	if err != nil {
		return nil, fmt.Errorf("list notarizations: %w", err)
	}

	var response NotarySubmissionsListResponse
	if err := decodeJSONInto(data, "failed to parse list response", &response); err != nil {
		return nil, err
	}

	return &response, nil
}

// UploadToS3 uploads file data to the S3 bucket using AWS Signature V4 authentication.
// This is a minimal implementation for the single PutObject operation needed by the Notary API.
func UploadToS3(ctx context.Context, creds S3Credentials, data io.Reader, payloadHash string, contentLength int64, contentType string) error {
	return MarkUploadDeadline(uploadToS3(ctx, creds, data, payloadHash, contentLength, contentType))
}

func uploadToS3(ctx context.Context, creds S3Credentials, data io.Reader, payloadHash string, contentLength int64, contentType string) error {
	if err := validateNotaryS3Credentials(creds); err != nil {
		return err
	}
	payloadHash = strings.TrimSpace(payloadHash)
	if payloadHash == "" {
		return fmt.Errorf("payload hash is required")
	}
	normalizedHash, err := validateNotarySHA256(payloadHash)
	if err != nil {
		return err
	}
	payloadHash = normalizedHash
	if contentLength <= 0 {
		return fmt.Errorf("content length must be positive")
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}

	if contentLength > notaryS3MaxSingleUploadBytes {
		return uploadMultipartToS3(ctx, creds, data, contentLength, contentType)
	}

	return uploadSinglePartToS3(ctx, creds, data, payloadHash, contentLength, contentType)
}

// NotaryUploadRefusedError is an HTTP failure from the storage that receives
// files to notarize. The commands keep exit code 1 for it.
type NotaryUploadRefusedError struct{ message string }

func (e *NotaryUploadRefusedError) Error() string { return e.message }

func newNotaryUploadRefusedError(step string, status int, body []byte) error {
	detail := cmp.Or(strings.TrimSpace(sanitizeErrorBody(body)), http.StatusText(status))
	return &NotaryUploadRefusedError{message: fmt.Sprintf("%s failed with status %d: %s", step, status, detail)}
}

func validateNotarySHA256(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) != sha256.Size*2 {
		return "", fmt.Errorf("SHA-256 hash must be exactly 64 hexadecimal characters")
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", fmt.Errorf("SHA-256 hash must contain only hexadecimal characters")
	}
	return strings.ToLower(value), nil
}

func validateNotarySubmissionID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("submission ID is required")
	}
	if len(value) != 36 {
		return "", fmt.Errorf("submission ID must be a valid UUID")
	}
	for index := 0; index < len(value); index++ {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if value[index] != '-' {
				return "", fmt.Errorf("submission ID must be a valid UUID")
			}
			continue
		}
		if !isHexDigit(value[index]) {
			return "", fmt.Errorf("submission ID must be a valid UUID")
		}
	}
	return value, nil
}

func isHexDigit(value byte) bool {
	return value >= '0' && value <= '9' || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F'
}

func validateNotaryS3Credentials(creds S3Credentials) error {
	if strings.TrimSpace(creds.AccessKeyID) == "" {
		return fmt.Errorf("S3 access key ID is required")
	}
	if strings.TrimSpace(creds.SecretAccessKey) == "" {
		return fmt.Errorf("S3 secret access key is required")
	}
	if strings.TrimSpace(creds.SessionToken) == "" {
		return fmt.Errorf("S3 session token is required")
	}
	if strings.TrimSpace(creds.Bucket) == "" {
		return fmt.Errorf("S3 bucket is required")
	}
	if err := validateNotaryS3Bucket(creds.Bucket); err != nil {
		return err
	}
	if strings.TrimSpace(creds.Object) == "" {
		return fmt.Errorf("S3 object is required")
	}
	return nil
}

func validateNotaryS3Bucket(bucket string) error {
	if len(bucket) < 3 || len(bucket) > 63 {
		return fmt.Errorf("invalid S3 bucket %q: length must be between 3 and 63 characters", bucket)
	}
	if strings.Contains(bucket, "..") {
		return fmt.Errorf("invalid S3 bucket %q: must not contain '..'", bucket)
	}
	for i := 0; i < len(bucket); i++ {
		ch := bucket[i]
		isLower := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '0' && ch <= '9'
		if !isLower && !isDigit && ch != '-' && ch != '.' {
			return fmt.Errorf("invalid S3 bucket %q: unsupported character %q", bucket, ch)
		}
		if (i == 0 || i == len(bucket)-1) && !isLower && !isDigit {
			return fmt.Errorf("invalid S3 bucket %q: must start and end with lowercase alphanumeric characters", bucket)
		}
	}
	return nil
}

var newNotaryS3HTTPClient = func() *http.Client {
	client, _ := newUploadClient()
	if http.DefaultClient != nil && http.DefaultClient.Transport != nil {
		client.Transport = http.DefaultClient.Transport
	}
	return clientWithoutRedirects(client)
}

func uploadSinglePartToS3(ctx context.Context, creds S3Credentials, data io.Reader, payloadHash string, contentLength int64, contentType string) error {
	encodedPath, err := encodeS3ObjectPath(creds.Object)
	if err != nil {
		return fmt.Errorf("encode S3 object key: %w", err)
	}

	// Build the S3 URL
	host := fmt.Sprintf("%s.s3.%s.amazonaws.com", creds.Bucket, notaryS3Region)
	url := fmt.Sprintf("https://%s%s", host, encodedPath)

	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")

	if err := readonly.Check(ctx, http.MethodPut, readonly.Target(url)); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "PUT", url, data)
	if err != nil {
		return fmt.Errorf("create S3 request: %w", err)
	}

	req.ContentLength = contentLength
	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Set("Content-Type", contentType)
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}

	signS3Request(req, creds, payloadHash, now)

	client := newNotaryS3HTTPClient()
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("S3 upload failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := readErrorBody(resp.Body)
		return newNotaryUploadRefusedError("S3 upload", resp.StatusCode, respBody)
	}

	return nil
}

func uploadMultipartToS3(ctx context.Context, creds S3Credentials, data io.Reader, contentLength int64, contentType string) error {
	encodedPath, err := encodeS3ObjectPath(creds.Object)
	if err != nil {
		return fmt.Errorf("encode S3 object key: %w", err)
	}

	host := fmt.Sprintf("%s.s3.%s.amazonaws.com", creds.Bucket, notaryS3Region)
	client := newNotaryS3HTTPClient()
	defer client.CloseIdleConnections()
	uploadID, err := createMultipartUpload(ctx, client, host, encodedPath, creds, contentType)
	if err != nil {
		return err
	}

	abortUpload := func() error {
		abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return abortMultipartUpload(abortCtx, client, host, encodedPath, creds, uploadID)
	}

	parts, err := uploadMultipartParts(ctx, client, host, encodedPath, creds, uploadID, data, contentLength)
	if err != nil {
		if abortErr := abortUpload(); abortErr != nil {
			return fmt.Errorf("%w (abort failed: %s)", err, abortErr.Error())
		}
		return err
	}

	if err := completeMultipartUploadWithClient(ctx, client, host, encodedPath, creds, uploadID, parts); err != nil {
		if abortErr := abortUpload(); abortErr != nil {
			return fmt.Errorf("%w (abort failed: %s)", err, abortErr.Error())
		}
		return err
	}

	return nil
}

type s3CompletedPart struct {
	PartNumber int
	ETag       string
}

func uploadMultipartParts(ctx context.Context, client *http.Client, host, encodedPath string, creds S3Credentials, uploadID string, data io.Reader, contentLength int64) ([]s3CompletedPart, error) {
	partSize := calculateMultipartPartSize(contentLength)
	partCount := int((contentLength + partSize - 1) / partSize)
	if partCount > notaryS3MaxParts {
		return nil, fmt.Errorf("multipart upload exceeds maximum parts (%d)", notaryS3MaxParts)
	}

	parts := make([]s3CompletedPart, 0, partCount)
	buffer := make([]byte, int(partSize))
	var offset int64

	for partNumber := 1; offset < contentLength; partNumber++ {
		remaining := contentLength - offset
		partBytes := buffer
		if remaining < int64(len(buffer)) {
			partBytes = buffer[:remaining]
		}

		if _, err := io.ReadFull(data, partBytes); err != nil {
			return nil, fmt.Errorf("read upload part %d: %w", partNumber, err)
		}

		etag, err := uploadMultipartPart(ctx, client, host, encodedPath, creds, uploadID, partNumber, partBytes)
		if err != nil {
			return nil, err
		}

		parts = append(parts, s3CompletedPart{
			PartNumber: partNumber,
			ETag:       normalizeETag(etag),
		})
		offset += int64(len(partBytes))
	}

	return parts, nil
}

func createMultipartUpload(ctx context.Context, client *http.Client, host, encodedPath string, creds S3Credentials, contentType string) (string, error) {
	query := url.Values{}
	query.Set("uploads", "")
	rawQuery := encodeS3Query(query)

	req, err := newS3Request(ctx, "POST", host, encodedPath, rawQuery, nil)
	if err != nil {
		return "", fmt.Errorf("create multipart request: %w", err)
	}

	payloadHash := sha256Hex(nil)
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	req.ContentLength = 0
	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if strings.TrimSpace(contentType) != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}
	signS3Request(req, creds, payloadHash, now)

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("create multipart upload failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := readErrorBody(resp.Body)
		return "", newNotaryUploadRefusedError("create multipart upload", resp.StatusCode, respBody)
	}

	type createMultipartUploadResult struct {
		UploadID string `xml:"UploadId"`
	}
	var result createMultipartUploadResult
	if err := xml.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("parse multipart upload response: %w", err)
	}
	if strings.TrimSpace(result.UploadID) == "" {
		return "", fmt.Errorf("multipart upload response missing upload ID")
	}
	return result.UploadID, nil
}

func uploadMultipartPart(ctx context.Context, client *http.Client, host, encodedPath string, creds S3Credentials, uploadID string, partNumber int, partBytes []byte) (string, error) {
	query := url.Values{}
	query.Set("partNumber", fmt.Sprintf("%d", partNumber))
	query.Set("uploadId", uploadID)
	rawQuery := encodeS3Query(query)
	payloadHash := sha256Hex(partBytes)

	return WithRetry(ctx, func() (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		req, err := newS3Request(ctx, "PUT", host, encodedPath, rawQuery, bytes.NewReader(partBytes))
		if err != nil {
			return "", fmt.Errorf("create multipart part request: %w", err)
		}

		now := time.Now().UTC()
		amzDate := now.Format("20060102T150405Z")
		req.ContentLength = int64(len(partBytes))
		req.Header.Set("Host", host)
		req.Header.Set("X-Amz-Date", amzDate)
		req.Header.Set("X-Amz-Content-Sha256", payloadHash)
		if creds.SessionToken != "" {
			req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
		}
		signS3Request(req, creds, payloadHash, now)

		resp, err := client.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
			uploadErr := fmt.Errorf("upload part %d failed: %w", partNumber, err)
			if isTransientTransportError(err) || isServerClosedIdleConnection(err) {
				return "", &RetryableError{Err: uploadErr}
			}
			return "", uploadErr
		}
		defer resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			respBody, _ := readErrorBody(resp.Body)
			statusErr := newNotaryUploadRefusedError(fmt.Sprintf("upload part %d", partNumber), resp.StatusCode, respBody)
			if isRetryableHTTPStatus(resp.StatusCode) {
				return "", &RetryableError{
					Err:        statusErr,
					RetryAfter: parseRetryAfterHeader(resp.Header.Get("Retry-After")),
				}
			}
			return "", statusErr
		}

		_, _ = io.Copy(io.Discard, resp.Body)

		etag := resp.Header.Get("ETag")
		if strings.TrimSpace(etag) == "" {
			return "", fmt.Errorf("upload part %d response missing ETag", partNumber)
		}

		return etag, nil
	}, ResolveRetryOptions())
}

func completeMultipartUploadWithClient(ctx context.Context, httpClient *http.Client, host, encodedPath string, creds S3Credentials, uploadID string, parts []s3CompletedPart) error {
	query := url.Values{}
	query.Set("uploadId", uploadID)
	rawQuery := encodeS3Query(query)

	type completeMultipartUploadPart struct {
		PartNumber int    `xml:"PartNumber"`
		ETag       string `xml:"ETag"`
	}
	type completeMultipartUploadRequest struct {
		XMLName xml.Name                      `xml:"CompleteMultipartUpload"`
		Parts   []completeMultipartUploadPart `xml:"Part"`
	}
	payload := completeMultipartUploadRequest{Parts: make([]completeMultipartUploadPart, 0, len(parts))}
	for _, part := range parts {
		payload.Parts = append(payload.Parts, completeMultipartUploadPart(part))
	}
	bodyBytes, err := xml.Marshal(payload)
	if err != nil {
		return fmt.Errorf("build complete multipart payload: %w", err)
	}

	req, err := newS3Request(ctx, "POST", host, encodedPath, rawQuery, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("create complete multipart request: %w", err)
	}

	payloadHash := sha256Hex(bodyBytes)
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	req.ContentLength = int64(len(bodyBytes))
	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Set("Content-Type", "application/xml")
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}
	signS3Request(req, creds, payloadHash, now)

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("complete multipart upload failed: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := readErrorBody(resp.Body)
	if err != nil {
		return fmt.Errorf("read complete multipart upload response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return newNotaryUploadRefusedError("complete multipart upload", resp.StatusCode, respBody)
	}

	decoder := xml.NewDecoder(bytes.NewReader(respBody))
	rootSeen := false
	rootClosed := false
	rootDepth := 0
	for {
		token, decodeErr := decoder.Token()
		if errors.Is(decodeErr, io.EOF) {
			if !rootSeen {
				return errors.New("parse complete multipart upload response: missing root element")
			}
			if !rootClosed {
				return errors.New("parse complete multipart upload response: incomplete root element")
			}
			break
		}
		if decodeErr != nil {
			return fmt.Errorf("parse complete multipart upload response: %w", decodeErr)
		}

		switch value := token.(type) {
		case xml.StartElement:
			if rootClosed {
				return errors.New("parse complete multipart upload response: multiple root elements")
			}
			if !rootSeen {
				rootSeen = true
				switch value.Name.Local {
				case "Error":
					return fmt.Errorf("complete multipart upload failed: %s", sanitizeErrorBody(respBody))
				case "CompleteMultipartUploadResult":
					// Consume the complete document so malformed success responses
					// cannot be mistaken for a completed upload.
				default:
					return fmt.Errorf("unexpected complete multipart upload response: %s", sanitizeErrorBody(respBody))
				}
			}
			rootDepth++
		case xml.EndElement:
			rootDepth--
			if rootDepth == 0 {
				rootClosed = true
			}
		case xml.CharData:
			if (!rootSeen || rootClosed) && len(bytes.TrimSpace(value)) != 0 {
				return errors.New("parse complete multipart upload response: character data outside root element")
			}
		}
	}
	return nil
}

func abortMultipartUpload(ctx context.Context, client *http.Client, host, encodedPath string, creds S3Credentials, uploadID string) error {
	query := url.Values{}
	query.Set("uploadId", uploadID)
	rawQuery := encodeS3Query(query)

	req, err := newS3Request(ctx, "DELETE", host, encodedPath, rawQuery, nil)
	if err != nil {
		return fmt.Errorf("create abort request: %w", err)
	}

	payloadHash := sha256Hex(nil)
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	req.ContentLength = 0
	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}
	signS3Request(req, creds, payloadHash, now)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("abort multipart upload failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := readErrorBody(resp.Body)
		return fmt.Errorf("abort multipart upload failed with status %d: %s", resp.StatusCode, sanitizeErrorBody(respBody))
	}
	return nil
}

// sha256Hex computes the SHA-256 hex digest of data.
func sha256Hex(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// hmacSHA256 computes HMAC-SHA256.
func hmacSHA256(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

// deriveSigningKey derives the AWS Signature V4 signing key.
func deriveSigningKey(secretKey, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secretKey), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	return kSigning
}

func encodeS3ObjectPath(object string) (string, error) {
	object = strings.TrimPrefix(strings.TrimSpace(object), "/")
	if object == "" {
		return "", fmt.Errorf("object key is required")
	}

	segments := strings.Split(object, "/")
	for i, segment := range segments {
		segments[i] = escapePathSegment(segment)
	}

	return "/" + strings.Join(segments, "/"), nil
}

func escapePathSegment(value string) string {
	var builder strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if (b >= 'A' && b <= 'Z') ||
			(b >= 'a' && b <= 'z') ||
			(b >= '0' && b <= '9') ||
			b == '-' || b == '_' || b == '.' || b == '~' {
			builder.WriteByte(b)
			continue
		}
		fmt.Fprintf(&builder, "%%%02X", b)
	}
	return builder.String()
}

func encodeS3Query(values url.Values) string {
	if len(values) == 0 {
		return ""
	}

	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0)
	for _, key := range keys {
		vals := values[key]
		sort.Strings(vals)
		for _, val := range vals {
			parts = append(parts, encodeQueryComponent(key)+"="+encodeQueryComponent(val))
		}
	}

	return strings.Join(parts, "&")
}

func encodeQueryComponent(value string) string {
	escaped := url.QueryEscape(value)
	escaped = strings.ReplaceAll(escaped, "+", "%20")
	escaped = strings.ReplaceAll(escaped, "%7E", "~")
	return escaped
}

func canonicalQueryString(values url.Values) string {
	return encodeS3Query(values)
}

func canonicalizeHeaders(headers map[string]string) (string, string) {
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var canonicalBuilder strings.Builder
	for _, key := range keys {
		value := strings.TrimSpace(headers[key])
		canonicalBuilder.WriteString(key)
		canonicalBuilder.WriteString(":")
		canonicalBuilder.WriteString(value)
		canonicalBuilder.WriteString("\n")
	}

	signedHeaders := strings.Join(keys, ";")
	return canonicalBuilder.String(), signedHeaders
}

func signS3Request(req *http.Request, creds S3Credentials, payloadHash string, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	headers := map[string]string{
		"host":                 req.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if contentType := req.Header.Get("Content-Type"); contentType != "" {
		headers["content-type"] = contentType
	}
	if securityToken := req.Header.Get("X-Amz-Security-Token"); securityToken != "" {
		headers["x-amz-security-token"] = securityToken
	}

	canonicalHeaders, signedHeaders := canonicalizeHeaders(headers)
	canonicalRequest := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		canonicalQueryString(req.URL.Query()),
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, notaryS3Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	signingKey := deriveSigningKey(creds.SecretAccessKey, dateStamp, notaryS3Region, "s3")
	signature := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		creds.AccessKeyID, credentialScope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)
}

func calculateMultipartPartSize(contentLength int64) int64 {
	partSize := int64(notaryS3DefaultPartSizeBytes)
	if contentLength <= partSize*notaryS3MaxParts {
		return partSize
	}

	partSize = max((contentLength+notaryS3MaxParts-1)/notaryS3MaxParts, notaryS3MinPartSizeBytes)
	return partSize
}

func normalizeETag(etag string) string {
	etag = strings.TrimSpace(etag)
	if etag == "" {
		return etag
	}
	if strings.HasPrefix(etag, "\"") && strings.HasSuffix(etag, "\"") {
		return etag
	}
	return `"` + etag + `"`
}

func newS3Request(ctx context.Context, method, host, encodedPath, rawQuery string, body io.Reader) (*http.Request, error) {
	url := fmt.Sprintf("https://%s%s", host, encodedPath)
	if rawQuery != "" {
		url = url + "?" + rawQuery
	}
	if err := readonly.Check(ctx, method, readonly.Target(url)); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Host = host
	return req, nil
}
