package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// Gist raw endpoints require a Git clone to read files over 10 MB.
const notebookSnippetPart = 5 << 20
const notebookCloudCipherLimit = notebookCloudAttachmentLimit + 12 + 16 // GCM nonce and tag.

func notebookSnippetName(part int) string {
	return fmt.Sprintf("attachment-%02d.b64", part+1)
}

type notebookCloudFile struct {
	Target  string
	Key     string
	Snippet string `json:",omitempty"`
}

func (f *notebookCloudFile) valid() bool {
	for _, value := range []string{f.Target, f.Key} {
		if len(value) != 64 || strings.Trim(value, "0123456789abcdef") != "" {
			return false
		}
	}
	return f.Snippet == "" || (syncPrefs{Kind: "GitHub Gist", URL: f.Snippet}).validate() == nil
}

// The location survives a profile rename, credential rotation and a restore on another device.
func notebookAttachmentTarget(p syncPrefs) string {
	var location []string
	switch {
	case p.isSnippet():
		if endpoint, err := p.snippetEndpoint(); err == nil {
			location = []string{endpoint.String()}
		}
	case p.isDrive():
		location = []string{p.Account, p.User, path.Dir(p.File)}
		if p.Kind == googleDrive && p.GoogleVisible {
			location = append(location, "drive.file")
		}
	case p.Kind == baiduDrive:
		location = []string{p.Account, p.User, p.URL, path.Dir(p.File)}
	case p.isFileServer():
		location = []string{strings.ToLower(p.Server.Address), strconv.Itoa(p.Server.Port), p.Server.User, path.Dir(p.File)}
	case p.isRepository():
		location = []string{p.repositoryServer(), p.URL, path.Dir(p.File)}
	default:
		u, err := url.Parse(p.URL)
		if err == nil {
			u.Path, u.RawPath = path.Dir(u.Path), ""
			location = []string{u.String()}
		}
	}
	return shaText([]byte(p.Kind + "\x00" + strings.Join(location, "\x00")))
}

func notebookAttachmentObject(p syncPrefs, b notebookBlock) (syncPrefs, error) {
	if b.Cloud == nil || b.Cloud.Target != notebookAttachmentTarget(p) {
		return syncPrefs{}, errors.New("请配置此附件原来使用的同步服务")
	}
	name := "sshsail-attachment-" + b.Asset + ".ssfile"
	switch {
	case p.isSnippet():
		p.URL, p.File = b.Cloud.Snippet, name
	case p.isDrive() || p.Kind == baiduDrive || p.isRepository() || p.isFileServer():
		p.File = path.Join(path.Dir(p.File), name)
	case p.describesObjectURL():
		u, err := url.Parse(p.URL)
		if err != nil {
			return syncPrefs{}, err
		}
		u.Path, u.RawPath = path.Join(path.Dir(u.Path), name), ""
		p.URL, p.File = u.String(), path.Join(path.Dir(p.File), name)
	}
	return p, p.validate()
}

func notebookAttachmentCipher(key string) (cipher.AEAD, error) {
	raw, err := hex.DecodeString(key)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	enc, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(enc)
}

type NotebookObject func(context.Context, SyncTarget, string, []byte) ([]byte, error)

func (p syncPrefs) NoteTarget() string { return notebookAttachmentTarget(p) }

func desktopNoteObject(secret string) NotebookObject {
	return func(ctx context.Context, target SyncTarget, method string, data []byte) ([]byte, error) {
		result, err := remoteObject(ctx, target, secret, method, data, "")
		return result.data, err
	}
}

func uploadNotebookAttachment(ctx context.Context, p syncPrefs, name string, raw []byte) (notebookBlock, error) {
	secret, err := p.credential("")
	if err != nil {
		return notebookBlock{}, err
	}
	return uploadNoteFile(ctx, p, name, raw, secret, desktopNoteObject(secret))
}

func uploadNoteFile(ctx context.Context, p syncPrefs, name string, raw []byte, secret string, object NotebookObject) (notebookBlock, error) {
	var empty notebookBlock
	if len(raw) > notebookCloudAttachmentLimit {
		return empty, errNotebookAttachmentTooLarge
	}
	if len(raw) <= notebookLocalAttachmentLimit || !validNotebookFilename(name) {
		return empty, errors.New("无效的笔记附件")
	}
	if err := p.validate(); err != nil {
		return empty, err
	}
	var key [32]byte
	rand.Read(key[:])
	cloud := &notebookCloudFile{Target: notebookAttachmentTarget(p), Key: hex.EncodeToString(key[:])}
	clear(key[:])
	b := notebookBlock{Kind: "cloud-file", Text: name, Asset: rand.Text(), Cloud: cloud, Width: 280, Height: 90}
	box, err := notebookAttachmentCipher(cloud.Key)
	if err != nil {
		return empty, err
	}
	data := box.Seal(nil, nil, raw, []byte(b.Asset))
	if p.isSnippet() {
		// Keep each attachment in its own private snippet so regular sync reads only its backup files.
		files := make(map[string]map[string]any)
		for start := 0; start < len(data); start += notebookSnippetPart {
			end := min(start+notebookSnippetPart, len(data))
			files[notebookSnippetName(start/notebookSnippetPart)] = map[string]any{"content": data[start:end]}
		}
		cloud.Snippet, err = createSnippetFiles(ctx, p, secret, "SshSail attachment", files)
		return b, err
	}
	target, err := notebookAttachmentObject(p, b)
	if err != nil {
		return empty, err
	}
	if _, err = object(ctx, target, "PUT", data); err != nil {
		return empty, err
	}
	return b, nil
}

func downloadNotebookAttachment(ctx context.Context, p syncPrefs, b notebookBlock) ([]byte, error) {
	secret, err := p.credential("")
	if err != nil {
		return nil, err
	}
	return downloadNoteFile(ctx, p, b, desktopNoteObject(secret))
}

func downloadNoteFile(ctx context.Context, p syncPrefs, b notebookBlock, object NotebookObject) ([]byte, error) {
	target, err := notebookAttachmentObject(p, b)
	if err != nil {
		return nil, err
	}
	box, err := notebookAttachmentCipher(b.Cloud.Key)
	if err != nil {
		return nil, err
	}
	method := "GET"
	if target.isSnippet() {
		method = "notebook-attachment"
	}
	result, err := object(ctx, target, method, nil)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("云端附件不存在")
	}
	if len(result) <= notebookLocalAttachmentLimit+box.Overhead() ||
		len(result) > notebookCloudAttachmentLimit+box.Overhead() {
		return nil, errors.New("无效的笔记附件")
	}
	raw, err := box.Open(result[:0], nil, result, []byte(b.Asset))
	if err != nil {
		return nil, errors.New("云端附件校验失败")
	}
	return raw, nil
}
