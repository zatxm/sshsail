package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

func escapedDrivePath(file string) string {
	parts := strings.Split(file, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func googleQueryValue(s string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(s) + "'"
}

func (a driveAPI) googleFind(ctx context.Context, space, query, duplicate string) (driveFile, error) {
	var f driveFile
	q := url.Values{"spaces": {space}, "q": {"trashed = false and " + query}, "fields": {"nextPageToken,items(id,etag)"}, "maxResults": {"2"}}
	// Drive allows duplicate names, including after concurrent first uploads.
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
				return f, errors.New(duplicate)
			}
			if item.ID == "" || strings.ContainsAny(item.ID, "/\r\n") {
				return f, errors.New("无效的同步版本")
			}
			f = item
		}
		if page.NextPageToken == "" {
			return f, nil
		}
		if page.NextPageToken == q.Get("pageToken") {
			return f, errors.New("无效的同步版本")
		}
		q.Set("pageToken", page.NextPageToken)
	}
}

func (a driveAPI) googleBackupFile(ctx context.Context, p syncPrefs, parent string) (driveFile, error) {
	space := "appDataFolder"
	query := "title = " + googleQueryValue(path.Base(p.File))
	if p.GoogleVisible {
		space = "drive"
		query += " and " + googleQueryValue(parent) + " in parents and 'me' in owners" +
			" and properties has { key='sshsailSync' and value='1' and visibility='PRIVATE' }"
	}
	return a.googleFind(ctx, space, query, "云盘中存在同名备份，请选择其他文件名")
}

func (a driveAPI) googleParent(ctx context.Context, p syncPrefs, create bool) (string, error) {
	if !p.GoogleVisible {
		return "appDataFolder", nil
	}
	parent := "root"
	dir := path.Dir(p.File)
	if dir == "." {
		return parent, nil
	}
	for name := range strings.SplitSeq(dir, "/") {
		query := "title = " + googleQueryValue(name) + " and " + googleQueryValue(parent) + " in parents" +
			" and 'me' in owners and mimeType = '" + googleFolderMIME + "'"
		const duplicate = "Google Drive中存在同名目录，请填写唯一的目录"
		item, err := a.googleFind(ctx, "drive", query, duplicate)
		if err != nil {
			return "", err
		}
		if item.ID == "" {
			if !create {
				return "", nil
			}
			payload, _ := json.Marshal(map[string]any{"name": name, "mimeType": googleFolderMIME, "parents": []string{parent}})
			err = a.createFolder(ctx, googleFilesV3+"?fields=id", payload, &item)
			if err != nil {
				return "", err
			}
			confirmed, err := a.googleFind(ctx, "drive", query, duplicate)
			if err != nil {
				return "", err
			}
			if confirmed.ID != "" && confirmed.ID != item.ID {
				return "", errors.New(duplicate)
			}
		}
		parent = item.ID
	}
	return parent, nil
}

type microsoftFolder struct {
	driveFile
	Folder *struct{}
}

func (a driveAPI) microsoftMakeDirs(ctx context.Context, dir string) error {
	var root driveFile
	if _, err := a.readJSON(ctx, graphRoot+"?$select=id", &root, false); err != nil {
		return err
	}
	parent := root.ID
	for name := range strings.SplitSeq(dir, "/") {
		if parent == "" || strings.ContainsAny(parent, "/\r\n") {
			return errors.New("无效的同步版本")
		}
		address := graphItems + url.PathEscape(parent)
		target := address + ":/" + url.PathEscape(name) + "?$select=id,folder"
		var item microsoftFolder
		found, err := a.readJSON(ctx, target, &item, true)
		if err != nil {
			return err
		}
		if !found {
			payload, _ := json.Marshal(map[string]any{"name": name, "folder": struct{}{}, "@microsoft.graph.conflictBehavior": "fail"})
			err = a.createFolder(ctx, address+"/children", payload, &item.driveFile)
			if err == nil {
				parent = item.ID
				continue
			}
			// A second device may have created the directory before this request.
			found, lookupErr := a.readJSON(ctx, target, &item, true)
			if lookupErr != nil || !found {
				return err
			}
		}
		if item.Folder == nil {
			return errors.New("OneDrive文件目录与同名文件冲突")
		}
		parent = item.ID
	}
	return nil
}

func (a driveAPI) createFolder(ctx context.Context, target string, payload []byte, item *driveFile) error {
	r, err := a.call(ctx, "POST", target, bytes.NewReader(payload), http.Header{"Content-Type": {"application/json"}})
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		return syncHTTPError(a.kind, r.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(item); err != nil {
		return err
	}
	if item.ID == "" || strings.ContainsAny(item.ID, "/\r\n") {
		return errors.New("无效的同步版本")
	}
	return nil
}
