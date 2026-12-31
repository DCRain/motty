package webdav

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Properties returns supported DAV properties of exactly one resource.
func (files *Files) Properties(ctx context.Context, name string) (map[string]string, error) {
	address, err := files.address(name)
	if err != nil {
		return nil, err
	}
	const query = `<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/><d:getcontenttype/><d:getcontentlength/><d:getlastmodified/><d:creationdate/><d:displayname/></d:prop></d:propfind>`
	response, err := files.client.do(ctx, "PROPFIND", address, []byte(query), map[string]string{
		"Depth": "0", "Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusMultiStatus {
		return nil, fileStatus(response)
	}
	target, err := url.Parse(address)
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
					Properties []struct {
						XMLName xml.Name
						Value   string `xml:",chardata"`
					} `xml:",any"`
				} `xml:"prop"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	// Decode DAV property names generically so absent properties stay absent.
	decoder := xml.NewDecoder(io.LimitReader(response.Body, 2<<20))
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	for _, item := range result.Responses {
		href, err := target.Parse(strings.TrimSpace(item.Href))
		if err != nil || !sameOrigin(href, target) || href.Path != target.Path {
			continue
		}
		if strings.Contains(item.Status, " 403 ") || strings.Contains(item.Status, " 401 ") {
			return nil, ErrUnauthorized
		}
		properties := make(map[string]string)
		for _, value := range item.Propstat {
			if strings.Contains(value.Status, " 403 ") || strings.Contains(value.Status, " 401 ") {
				return nil, ErrUnauthorized
			}
			if !strings.Contains(value.Status, " 200 ") {
				continue
			}
			for _, property := range value.Prop.Properties {
				if property.XMLName.Space == "DAV:" && property.Value != "" {
					properties[property.XMLName.Local] = property.Value
				}
			}
		}
		return properties, nil
	}
	return nil, ErrNotFound
}
