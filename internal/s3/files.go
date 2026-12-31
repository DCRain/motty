package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"motty/internal/cloudsync"
)

// Files provides bucket-scoped operations for the file browser.
type Files struct {
	client *Client
}

func NewFiles(config Config, transport *http.Client) (*Files, error) {
	config.Key = DefaultKey
	if address, err := url.Parse(strings.TrimSpace(config.Endpoint)); err != nil || address.Host == "" || address.User != nil || address.RawQuery != "" || address.Fragment != "" {
		return nil, errors.New("s3: invalid endpoint")
	}
	client, err := New(config, transport)
	if err != nil {
		return nil, err
	}
	// A redirected request would require a new signature.
	client.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Files{client: client}, nil
}

type FileObject struct {
	ETag         string    `xml:"ETag"`
	Key          string    `xml:"Key"`
	Size         int64     `xml:"Size"`
	LastModified time.Time `xml:"LastModified"`
}

type FilePage struct {
	XMLName  xml.Name     `xml:"ListBucketResult"`
	Objects  []FileObject `xml:"Contents"`
	Prefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
	Truncated bool   `xml:"IsTruncated"`
	NextToken string `xml:"NextContinuationToken"`
}

// ListPage lists one page. An empty delimiter enumerates all objects under
// prefix. A slash delimiter groups descendants by their immediate prefix.
func (files *Files) ListPage(ctx context.Context, prefix, delimiter, token string) (FilePage, error) {
	target := files.client.bucketAddress()
	query := map[string]string{"list-type": "2", "prefix": prefix, "encoding-type": "url"}
	if delimiter != "" {
		query["delimiter"] = delimiter
	}
	if token != "" {
		query["continuation-token"] = token
	}
	target.RawQuery = encodeQuery(query)
	response, err := files.client.doTarget(ctx, http.MethodGet, target, nil, nil)
	if err != nil {
		return FilePage{}, err
	}
	defer response.Body.Close()
	if _, err := check(response); err != nil {
		return FilePage{}, err
	}
	var result FilePage
	var wire struct {
		*FilePage
		Encoding string `xml:"EncodingType"`
	}
	wire.FilePage = &result
	if err := xml.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(&wire); err != nil {
		return FilePage{}, err
	}
	if (result.Truncated && result.NextToken == "") || (token != "" && result.NextToken == token) {
		return FilePage{}, errors.New("s3: invalid continuation token")
	}
	if wire.Encoding == "url" {
		for i := range result.Objects {
			key, err := url.QueryUnescape(result.Objects[i].Key)
			if err != nil {
				return FilePage{}, err
			}
			result.Objects[i].Key = key
		}
		for i := range result.Prefixes {
			prefix, err := url.QueryUnescape(result.Prefixes[i].Prefix)
			if err != nil {
				return FilePage{}, err
			}
			result.Prefixes[i].Prefix = prefix
		}
	}
	return result, nil
}

// Open returns a streaming response owned by the caller.
func (files *Files) Open(ctx context.Context, key string) (*http.Response, error) {
	return files.objectRequest(ctx, http.MethodGet, key, nil)
}

func (files *Files) Delete(ctx context.Context, key string) error {
	response, err := files.objectRequest(ctx, http.MethodDelete, key, nil)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

// Copy leaves the source in place. S3 can send an error inside a 200 response.
func (files *Files) Copy(ctx context.Context, source, destination string) error {
	segments := strings.Split(files.client.config.Bucket+"/"+source, "/")
	for i, segment := range segments {
		segments[i] = awsEscape(segment)
	}
	response, err := files.objectRequest(ctx, http.MethodPut, destination, map[string]string{
		"X-Amz-Copy-Source": "/" + strings.Join(segments, "/"),
	})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var result struct {
		XMLName xml.Name
		serviceError
	}
	if err := xml.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
		return err
	}
	if result.XMLName.Local != "CopyObjectResult" {
		return fmt.Errorf("s3: copy failed (%s)", result.Code)
	}
	return nil
}

// Put streams an object. payloadSHA256 is the hex digest of the complete body.
// Supplying it permits signing with providers that require signed payloads.
func (files *Files) Put(ctx context.Context, key string, body io.Reader, size int64, payloadSHA256 string, replace bool) error {
	digest, err := hex.DecodeString(payloadSHA256)
	if err != nil || len(digest) != sha256.Size || size < 0 {
		return errors.New("s3: upload requires a size and SHA-256 digest")
	}
	if size == 0 {
		body = http.NoBody
	} else if body == nil {
		return errors.New("s3: upload body is missing")
	}
	target := files.client.addressForKey(key)
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, target.String(), body)
	if err != nil {
		return err
	}
	request.ContentLength = size
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("X-Amz-Content-Sha256", payloadSHA256)
	if !replace {
		request.Header.Set("If-None-Match", "*")
	}
	client := files.client
	now := time.Now
	if client.Now != nil {
		now = client.Now
	}
	signV4(request, payloadSHA256, client.config.AccessKey, client.config.Secret, client.config.Region, "s3", now())
	response, err := client.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusPreconditionFailed {
		return cloudsync.ErrChanged
	}
	_, err = check(response)
	return err
}

func (files *Files) objectRequest(ctx context.Context, method, key string, headers map[string]string) (*http.Response, error) {
	response, err := files.client.doTarget(ctx, method, files.client.addressForKey(key), nil, headers)
	if err != nil {
		return nil, err
	}
	if _, err := check(response); err != nil {
		response.Body.Close()
		return nil, err
	}
	return response, nil
}
