package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Properties retrieves object headers without reading its content.
func (files *Files) Properties(ctx context.Context, key string) (http.Header, error) {
	response, err := files.objectRequest(ctx, http.MethodHead, key, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	return response.Header, nil
}

// PresignDownload signs the final S3 API URL using AWS SigV4 query authentication.
func (files *Files) PresignDownload(key, endpoint string, validity time.Duration, now time.Time) (string, time.Time, error) {
	if key == "" || validity < time.Second || validity > 7*24*time.Hour || validity%time.Second != 0 {
		return "", time.Time{}, errors.New("s3: invalid download key or expiration")
	}
	client := files.client
	if endpoint != "" {
		config := client.config
		config.Endpoint = endpoint
		external, err := NewFiles(config, nil)
		if err != nil {
			return "", time.Time{}, err
		}
		client = external.client
	}
	target := client.addressForKey(key)
	now = now.UTC().Truncate(time.Second)
	stamp := now.Format(dateLayout)
	day := stamp[:8]
	scope := day + "/" + client.config.Region + "/s3/aws4_request"
	query := map[string]string{
		"X-Amz-Algorithm":     algorithm,
		"X-Amz-Credential":    client.config.AccessKey + "/" + scope,
		"X-Amz-Date":          stamp,
		"X-Amz-Expires":       strconv.FormatInt(int64(validity/time.Second), 10),
		"X-Amz-SignedHeaders": "host",
	}
	canonical := strings.Join([]string{
		http.MethodGet, target.EscapedPath(), encodeQuery(query), "host:" + target.Host + "\n", "host", "UNSIGNED-PAYLOAD",
	}, "\n")
	digest := sha256.Sum256([]byte(canonical))
	toSign := algorithm + "\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(digest[:])
	keyDate := hmacSHA256([]byte("AWS4"+client.config.Secret), day)
	keyRegion := hmacSHA256(keyDate, client.config.Region)
	keyService := hmacSHA256(keyRegion, "s3")
	signingKey := hmacSHA256(keyService, "aws4_request")
	query["X-Amz-Signature"] = hex.EncodeToString(hmacSHA256(signingKey, toSign))
	target.RawQuery = encodeQuery(query)
	return target.String(), now.Add(validity), nil
}
