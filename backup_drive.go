package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const googleFiles = "https://www.googleapis.com/drive/v2/files"
const googleUpload = "https://www.googleapis.com/upload/drive/v2/files"
const graphRoot = "https://graph.microsoft.com/v1.0/me/drive/special/approot"
const graphItems = "https://graph.microsoft.com/v1.0/me/drive/items/"

type driveAPI struct {
	kind, token string
	client      *http.Client
}

func (a driveAPI) call(ctx context.Context, method, target string, body io.Reader, headers http.Header) (*http.Response, error) {
	if headers == nil {
		headers = make(http.Header)
	}
	headers.Set("Authorization", "Bearer "+a.token)
	return backupRequest(ctx, a.client, method, target, body, headers)
}
func (a driveAPI) readJSON(ctx context.Context, target string, v any, missingOK bool) (bool, error) {
	r, err := a.call(ctx, "GET", target, nil, nil)
	if err != nil {
		return false, err
	}
	defer r.Body.Close()
	if r.StatusCode == 404 && missingOK {
		return false, nil
	}
	if r.StatusCode != 200 {
		return false, syncHTTPError(a.kind, r.StatusCode)
	}
	return true, json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}
func (a driveAPI) account(ctx context.Context) (string, error) {
	var id string
	if a.kind == googleDrive {
		var info struct {
			User struct {
				PermissionID string `json:"permissionId"`
			}
		}
		_, err := a.readJSON(ctx, "https://www.googleapis.com/drive/v3/about?fields=user(permissionId)", &info, false)
		if err != nil {
			return "", err
		}
		id = info.User.PermissionID
	} else {
		var root struct {
			ID              string
			ParentReference struct{ DriveID string }
		}
		_, err := a.readJSON(ctx, graphRoot+"?$select=id,parentReference", &root, false)
		if err != nil {
			return "", err
		}
		if root.ID != "" {
			id = root.ParentReference.DriveID + "/" + root.ID
		}
	}
	if id == "" {
		return "", errors.New("无法识别云盘账号")
	}
	return id, nil
}

type driveFile struct{ ID, ETag string }

func (a driveAPI) locate(ctx context.Context, file string) (driveFile, error) {
	var f driveFile
	if a.kind == oneDrive {
		_, err := a.readJSON(ctx, graphRoot+":/"+url.PathEscape(file)+"?$select=id,eTag", &f, true)
		if err != nil {
			return f, err
		}
	} else {
		quoted := strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(file)
		q := url.Values{"spaces": {"appDataFolder"}, "q": {"trashed = false and title = '" + quoted + "'"}, "fields": {"nextPageToken,items(id,etag)"}, "maxResults": {"2"}}
		// Drive accepts duplicate names. Never choose one arbitrarily after concurrent first uploads.
		for {
			var page struct {
				Items         []driveFile
				NextPageToken string
			}
			if _, err := a.readJSON(ctx, googleFiles+"?"+q.Encode(), &page, false); err != nil {
				return f, err
			}
			for _, item := range page.Items {
				if f.ID != "" {
					return f, errors.New("云盘中存在同名备份，请选择其他文件名")
				}
				if item.ID == "" {
					return f, errors.New("无效的同步版本")
				}
				f = item
			}
			if page.NextPageToken == "" {
				break
			}
			if page.NextPageToken == q.Get("pageToken") {
				return f, errors.New("无效的同步版本")
			}
			q.Set("pageToken", page.NextPageToken)
		}
	}
	if f.ID != "" && (!strongTag(f.ETag) || strings.ContainsAny(f.ID, "/\r\n")) {
		return f, errors.New("无效的同步版本")
	}
	return f, nil
}

func (f driveFile) version() string {
	if f.ID == "" {
		return ""
	}
	return f.ID + "\n" + f.ETag
}

func cloudDriveObject(ctx context.Context, p syncPrefs, credential, method string, data []byte, previous string) (remoteBackup, error) {
	var empty remoteBackup
	client, err := p.httpClient(90 * time.Second)
	if err != nil {
		return empty, err
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	token, err := driveAccess(ctx, p, credential, client)
	if err != nil {
		return empty, err
	}
	api := driveAPI{p.Kind, token, client}
	return api.object(ctx, p, method, data, previous)
}
func (a driveAPI) object(ctx context.Context, p syncPrefs, method string, data []byte, previous string) (remoteBackup, error) {
	var empty remoteBackup
	f, err := a.locate(ctx, p.File)
	if err != nil {
		return empty, err
	}
	switch method {
	case "version":
		return remoteBackup{version: f.version()}, nil
	case "probe":
		id, e := a.account(ctx)
		if e == nil && p.Account != "" && p.Account != id {
			return empty, errors.New("云盘账号已更改，请重新授权")
		}
		return empty, e
	case "GET":
		if f.ID == "" {
			return empty, nil
		}
		target := googleFiles + "/" + url.PathEscape(f.ID) + "?alt=media"
		if a.kind == oneDrive {
			target = graphItems + url.PathEscape(f.ID) + "/content"
		}
		r, err := a.call(ctx, "GET", target, nil, http.Header{"If-Match": {f.ETag}})
		if err != nil {
			return empty, err
		}
		defer r.Body.Close()
		if a.kind == oneDrive && (r.StatusCode == 302 || r.StatusCode == 307) {
			// Graph's short-lived download URL is already authorized. It must not receive the account token.
			location, e := r.Location()
			if e != nil || location.Scheme != "https" || location.Host == "" || location.User != nil {
				return empty, errors.New("无效的云盘下载地址")
			}
			r, e = backupRequest(ctx, a.client, "GET", location.String(), nil, nil)
			if e != nil {
				return empty, e
			}
			defer r.Body.Close()
		}
		if r.StatusCode != 200 {
			return empty, syncHTTPError(a.kind, r.StatusCode)
		}
		b, err := backupBytes(r.Body)
		if err != nil {
			return empty, err
		}
		return remoteBackup{b, f.version()}, nil
	case "PUT":
		if f.version() != previous {
			return empty, errors.New("远程文件已更改，请重试")
		}
		if a.kind == googleDrive {
			err = a.googlePut(ctx, p.File, f, data)
		} else {
			err = a.microsoftPut(ctx, p.File, f, data)
		}
		return empty, err
	default:
		return empty, errors.New("无效的同步操作")
	}
}

func (a driveAPI) microsoftPut(ctx context.Context, name string, f driveFile, data []byte) error {
	target := graphRoot + ":/" + url.PathEscape(name) + ":/createUploadSession"
	mode := "fail"
	h := http.Header{"Content-Type": {"application/json"}}
	if f.ID != "" {
		target = graphItems + url.PathEscape(f.ID) + "/createUploadSession"
		h.Set("If-Match", f.ETag)
		mode = "replace"
	}
	payload, _ := json.Marshal(map[string]any{"item": map[string]string{"name": name, "@microsoft.graph.conflictBehavior": mode}})
	res, err := a.call(ctx, "POST", target, bytes.NewReader(payload), h)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return syncHTTPError(a.kind, res.StatusCode)
	}
	var session struct {
		URL string `json:"uploadUrl"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&session); err != nil {
		return err
	}
	u, err := url.Parse(session.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" {
		return errors.New("无效的云盘上传地址")
	}
	// Graph requires sequential chunks aligned to 320 KiB and no bearer token on this URL.
	const chunk = 10 << 20
	for start := 0; start < len(data); start += chunk {
		end := min(start+chunk, len(data))
		headers := http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(data))}}
		if f.ID != "" {
			headers.Set("If-Match", f.ETag)
		}
		r, err := backupRequest(ctx, a.client, "PUT", session.URL, bytes.NewReader(data[start:end]), headers)
		if err != nil {
			return err
		}
		r.Body.Close()
		if r.StatusCode == 202 && end < len(data) {
			continue
		}
		if (r.StatusCode == 200 || r.StatusCode == 201) && end == len(data) {
			return nil
		}
		return syncHTTPError(a.kind, r.StatusCode)
	}
	return errors.New("无效的同步版本")
}
func (a driveAPI) googlePut(ctx context.Context, name string, f driveFile, data []byte) error {
	method, target, metadata := "POST", "https://www.googleapis.com/upload/drive/v3/files", map[string]any{"name": name, "parents": []string{"appDataFolder"}, "mimeType": "application/octet-stream"}
	h := http.Header{"Content-Type": {"application/json"}, "X-Upload-Content-Type": {"application/octet-stream"}, "X-Upload-Content-Length": {strconv.Itoa(len(data))}}
	if f.ID != "" {
		method, target, metadata = "PUT", googleUpload+"/"+url.PathEscape(f.ID), map[string]any{}
		h.Set("If-Match", f.ETag)
	}
	b, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	r, err := a.call(ctx, method, target+"?uploadType=resumable", bytes.NewReader(b), h)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		return syncHTTPError(a.kind, r.StatusCode)
	}
	location, err := r.Location()
	if err != nil || location.Scheme != "https" || location.User != nil || !(location.Host == "www.googleapis.com" || location.Host == "content.googleapis.com" || location.Host == "upload.googleapis.com") {
		return errors.New("无效的云盘上传地址")
	}
	// An upload session URL carries its own authorization.
	headers := http.Header{"Content-Type": {"application/octet-stream"}}
	if f.ID != "" {
		headers.Set("If-Match", f.ETag)
	}
	res, err := backupRequest(ctx, a.client, "PUT", location.String(), bytes.NewReader(data), headers)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return syncHTTPError(a.kind, res.StatusCode)
	}
	if f.ID == "" {
		_, err = a.locate(ctx, name)
	}
	return err
}
