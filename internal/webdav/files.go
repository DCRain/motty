package webdav

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Files provides directory and streaming file operations for the workbench.
type Files struct {
	client *Client
}

func NewFiles(config Config, transport *http.Client) (*Files, error) {
	if address, err := url.Parse(strings.TrimSpace(config.URL)); err != nil || address.Host == "" || address.User != nil || address.RawQuery != "" || address.Fragment != "" {
		return nil, errors.New("webdav: invalid endpoint")
	}
	config.Path = "file"
	client, err := New(config, transport)
	if err != nil {
		return nil, err
	}
	// Use the configured origin and collection for every operation.
	client.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Files{client: client}, nil
}

type FileEntry struct {
	ETag     string
	Name     string
	Size     int64
	Modified time.Time
	Dir      bool
}

func (files *Files) address(name string) (string, error) {
	if name != "" {
		for _, segment := range strings.Split(strings.TrimSuffix(name, "/"), "/") {
			if segment == "" || segment == "." || segment == ".." || strings.ContainsAny(segment, "\\\x00") {
				return "", errors.New("webdav: invalid relative path")
			}
		}
	}
	return files.client.address(name), nil
}

func (files *Files) ReadDir(ctx context.Context, folder string) ([]FileEntry, error) {
	if folder != "" {
		folder = strings.TrimSuffix(folder, "/") + "/"
	}
	address, err := files.address(folder)
	if err != nil {
		return nil, err
	}
	const query = `<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getcontentlength/><d:getlastmodified/><d:getetag/></d:prop></d:propfind>`
	response, err := files.client.do(ctx, "PROPFIND", address, []byte(query), map[string]string{
		"Depth": "1", "Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusMultiStatus {
		return nil, fileStatus(response)
	}
	root, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	var result struct {
		XMLName   xml.Name `xml:"DAV: multistatus"`
		Responses []struct {
			Href     string `xml:"href"`
			Status   string `xml:"status"`
			Propstat []struct {
				Status string `xml:"status"`
				Prop   struct {
					Resource struct {
						Collection *struct{} `xml:"collection"`
					} `xml:"resourcetype"`
					Size     string `xml:"getcontentlength"`
					Modified string `xml:"getlastmodified"`
					ETag     string `xml:"getetag"`
				} `xml:"prop"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	if err := xml.NewDecoder(io.LimitReader(response.Body, 32<<20)).Decode(&result); err != nil {
		return nil, err
	}
	var entries []FileEntry
	for _, item := range result.Responses {
		href, err := root.Parse(strings.TrimSpace(item.Href))
		if err != nil || !sameOrigin(href, root) || href.User != nil {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(href.Path, root.Path), "/")
		if !strings.HasPrefix(href.Path, root.Path) || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
			continue
		}
		if item.Status != "" && !strings.Contains(item.Status, " 200 ") {
			return nil, fmt.Errorf("webdav: listing entry %q failed", name)
		}
		entry := FileEntry{Name: name, Dir: strings.HasSuffix(href.Path, "/")}
		for _, value := range item.Propstat {
			if !strings.Contains(value.Status, " 200 ") {
				continue
			}
			entry.Dir = entry.Dir || value.Prop.Resource.Collection != nil
			if value.Prop.ETag != "" {
				entry.ETag = value.Prop.ETag
			}
			if size, err := strconv.ParseInt(value.Prop.Size, 10, 64); err == nil && size >= 0 {
				entry.Size = size
			}
			if modified, err := http.ParseTime(value.Prop.Modified); err == nil {
				entry.Modified = modified
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (files *Files) Open(ctx context.Context, name string) (*http.Response, error) {
	return files.request(ctx, http.MethodGet, name, nil, 0, nil)
}

func (files *Files) Put(ctx context.Context, name string, body io.Reader, size int64, replace bool) error {
	if size < 0 || (size > 0 && body == nil) {
		return errors.New("webdav: upload requires a body and its size")
	}
	if size == 0 {
		body = http.NoBody
	}
	headers := map[string]string{"Content-Type": "application/octet-stream"}
	if !replace {
		headers["If-None-Match"] = "*"
	}
	return files.mutate(ctx, http.MethodPut, name, body, size, headers)
}

func (files *Files) Mkdir(ctx context.Context, name string) error {
	return files.mutate(ctx, "MKCOL", name, nil, 0, nil)
}

func (files *Files) Delete(ctx context.Context, name string) error {
	return files.mutate(ctx, http.MethodDelete, name, nil, 0, nil)
}

func (files *Files) Move(ctx context.Context, source, destination string, replace bool) error {
	if destination == "" {
		return errors.New("webdav: cannot replace the connection root")
	}
	target, err := files.address(destination)
	if err != nil {
		return err
	}
	overwrite := "F"
	if replace {
		overwrite = "T"
	}
	return files.mutate(ctx, "MOVE", source, nil, 0, map[string]string{"Destination": target, "Overwrite": overwrite})
}

func (files *Files) mutate(ctx context.Context, method, name string, body io.Reader, size int64, headers map[string]string) error {
	if name == "" {
		return errors.New("webdav: cannot modify the connection root")
	}
	response, err := files.request(ctx, method, name, body, size, headers)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusMultiStatus {
		return errors.New("webdav: the server reported a partial result")
	}
	return nil
}

func (files *Files) request(ctx context.Context, method, name string, body io.Reader, size int64, headers map[string]string) (*http.Response, error) {
	address, err := files.address(name)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	request.ContentLength = size
	request.SetBasicAuth(files.client.config.User, files.client.config.Password)
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := files.client.http.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, fileStatus(response)
	}
	return response, nil
}

func fileStatus(response *http.Response) error {
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusPreconditionFailed:
		return ErrChanged
	default:
		return fmt.Errorf("webdav: the server answered %s", response.Status)
	}
}
