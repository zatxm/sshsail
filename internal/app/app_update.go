package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	updateReleasesURL = "https://github.com/zatxm/sshsail/releases"
	updateLatestAPI   = "https://api.github.com/repos/zatxm/sshsail/releases/latest"
	maxUpdateSize     = 512 << 20
)

var githubUpdateClient = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		host := req.URL.Hostname()
		if len(via) >= 10 || req.URL.Scheme != "https" ||
			(host != "github.com" && host != "api.github.com" && !strings.HasSuffix(host, ".githubusercontent.com")) {
			return errors.New("GitHub更新地址重定向无效")
		}
		return nil
	},
}

func appUpdateClient(enabled bool, proxy string) (*http.Client, func(), error) {
	transport, err := proxyTransport(enabled, proxy)
	if err != nil {
		return nil, nil, err
	}
	client := *githubUpdateClient
	client.Transport = transport
	return &client, transport.CloseIdleConnections, nil
}

type AppUpdate struct {
	Version  string
	Newer    bool
	Asset    updateAsset
	NotesURL string
}

type updateAsset struct {
	Name, URL, SHA256 string
	Size              int64
}

func updateVersion(s string) ([3]uint64, error) {
	var version [3]uint64
	values := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(values) != len(version) {
		return version, errors.New("无效的版本号")
	}
	for i, text := range values {
		n, err := strconv.ParseUint(text, 10, 64)
		if err != nil {
			return version, errors.New("无效的版本号")
		}
		version[i] = n
	}
	return version, nil
}

func updatePackage(version, system, arch, format string) string {
	if arch != "amd64" && arch != "arm64" {
		return ""
	}
	switch system {
	case "android":
		return "sshsail-" + version + "-android-" + arch + ".apk"
	case "windows":
		if format == "portable" {
			return "SshSail-" + version + "-windows-" + arch + "-portable.zip"
		}
		return "SshSail-" + version + "-windows-" + arch + "-setup.exe"
	case "darwin":
		return "SshSail-" + version + "-macos-" + arch + ".pkg"
	case "linux":
		machine := "x86_64"
		if arch == "arm64" {
			machine = "aarch64"
		}
		switch format {
		case "deb":
			return "sshsail_" + version + "_" + arch + ".deb"
		case "rpm":
			return "sshsail-" + version + "-1." + machine + ".rpm"
		case "arch":
			return "sshsail-" + version + "-1-" + machine + ".pkg.tar.zst"
		default:
			return "sshsail-" + version + "-linux-" + arch + ".tar.gz"
		}
	}
	return ""
}

func linuxUpdateFormat(executable, osRelease string) string {
	if executable != "/usr/bin/sshsail" && executable != "/bin/sshsail" {
		return ""
	}
	var id, like string
	for line := range strings.SplitSeq(osRelease, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "ID":
			id = strings.Trim(value, "'\"")
		case "ID_LIKE":
			like = strings.Trim(value, "'\"")
		}
	}
	for _, name := range strings.Fields(id + " " + like) {
		switch name {
		case "ubuntu", "debian":
			return "deb"
		case "fedora", "rhel", "centos", "suse", "opensuse", "opensuse-tumbleweed", "opensuse-leap":
			return "rpm"
		case "arch", "archlinux":
			return "arch"
		}
	}
	return ""
}

func CheckAppUpdate(ctx context.Context, current, system, format string, useProxy bool, proxy string) (AppUpdate, error) {
	client, closeClient, err := appUpdateClient(useProxy, proxy)
	if err != nil {
		return AppUpdate{}, err
	}
	defer closeClient()
	if system == "ios" {
		return checkAppStore(ctx, client, current)
	}
	return fetchAppUpdate(ctx, client, updateLatestAPI, current, system, runtime.GOARCH, format)
}

func checkAppStore(ctx context.Context, client *http.Client, current string) (AppUpdate, error) {
	const bundle = "io.github.zatxm.sshsail"
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://itunes.apple.com/lookup?bundleId="+bundle, nil)
	if err != nil {
		return AppUpdate{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return AppUpdate{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return AppUpdate{}, fmt.Errorf("App Store HTTP %d", resp.StatusCode)
	}
	var data struct {
		Results []struct {
			BundleID, Version string
			TrackID           int64
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil {
		return AppUpdate{}, err
	}
	for _, item := range data.Results {
		if item.BundleID == bundle && item.TrackID > 0 {
			currentVersion, err := updateVersion(current)
			if err != nil {
				return AppUpdate{}, err
			}
			latest, err := updateVersion(item.Version)
			if err != nil {
				return AppUpdate{}, err
			}
			return AppUpdate{Version: item.Version, Newer: slices.Compare(latest[:], currentVersion[:]) > 0,
				NotesURL: fmt.Sprintf("https://apps.apple.com/app/id%d", item.TrackID)}, nil
		}
	}
	return AppUpdate{}, errors.New("App Store 暂无可用的 SshSail 版本")
}

func (u AppUpdate) Download(ctx context.Context, useProxy bool, proxy, path string, report func(int)) error {
	client, closeClient, err := appUpdateClient(useProxy, proxy)
	if err != nil {
		return err
	}
	defer closeClient()
	return downloadAppUpdate(ctx, client, u.Asset, path, report)
}

func fetchAppUpdate(ctx context.Context, client *http.Client, endpoint, current, system, arch, format string) (AppUpdate, error) {
	var update AppUpdate
	local, err := updateVersion(current)
	if err != nil {
		return update, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return update, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "SshSail/"+current)
	res, err := client.Do(req)
	if err != nil {
		return update, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return update, fmt.Errorf("GitHub HTTP %d", res.StatusCode)
	}
	var wire struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			State  string `json:"state"`
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&wire); err != nil {
		return update, err
	}
	if wire.Draft || wire.Prerelease {
		return update, errors.New("未找到正式版本")
	}
	latest, err := updateVersion(wire.Tag)
	if err != nil {
		return update, err
	}
	update.Version = strings.TrimPrefix(wire.Tag, "v")
	update.NotesURL = updateReleasesURL + "/tag/" + wire.Tag
	update.Newer = slices.Compare(latest[:], local[:]) > 0
	if !update.Newer {
		return update, nil
	}
	want := updatePackage(update.Version, system, arch, format)
	for _, asset := range wire.Assets {
		if want == "" || asset.Name != want || asset.State != "uploaded" || asset.Size <= 0 || asset.Size > maxUpdateSize {
			continue
		}
		digest, ok := strings.CutPrefix(asset.Digest, "sha256:")
		decoded, err := hex.DecodeString(digest)
		if !ok || err != nil || len(decoded) != sha256.Size {
			continue
		}
		update.Asset = updateAsset{
			Name: want, URL: updateReleasesURL + "/download/" + wire.Tag + "/" + want,
			SHA256: strings.ToLower(digest), Size: asset.Size,
		}
		break
	}
	return update, nil
}

func downloadAppUpdate(ctx context.Context, client *http.Client, asset updateAsset, path string, report func(int)) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "SshSail/"+version)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub HTTP %d", res.StatusCode)
	}
	if res.ContentLength >= 0 && res.ContentLength != asset.Size {
		return errors.New("安装包大小校验失败")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".sshsail-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	checksum := sha256.New()
	output := io.MultiWriter(file, checksum)
	if report != nil && asset.Size > 0 {
		output = io.MultiWriter(output, &updateDownloadProgress{total: asset.Size, report: report})
	}
	n, copyErr := io.Copy(output, io.LimitReader(res.Body, asset.Size+1))
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr, ctx.Err()); err != nil {
		return err
	}
	if n != asset.Size {
		return errors.New("安装包大小校验失败")
	}
	if hex.EncodeToString(checksum.Sum(nil)) != asset.SHA256 {
		return errors.New("安装包SHA-256校验失败")
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	if report != nil {
		report(100)
	}
	return nil
}

type updateDownloadProgress struct {
	total, received int64
	percent         int
	last            time.Time
	report          func(int)
}

func (p *updateDownloadProgress) Write(data []byte) (int, error) {
	p.received += int64(len(data))
	percent := min(99, int(p.received*100/p.total))
	if percent > p.percent && time.Since(p.last) >= 100*time.Millisecond {
		p.percent, p.last = percent, time.Now()
		p.report(percent)
	}
	return len(data), nil
}
