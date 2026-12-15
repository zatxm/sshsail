package main

import (
	"context"
	"crypto/rand"
	"errors"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26/ui"
)

func (p syncPrefs) credential(entered string) (string, error) {
	if entered == "" && p.KeyRef != "" {
		return keyring.Get(credentialsService, p.KeyRef)
	}
	return entered, nil
}

// Write new secrets first, then publish settings. Old references stay usable if either write fails.
func (a *workspace) persistSync(p syncPrefs, credential, password string, auto bool) error {
	old := a.cfg.syncService(p.ID)
	if p.ID == "" {
		p.ID = rand.Text()
	} else if old.Kind == "" {
		return errors.New("同步服务已更改，请重试")
	}
	var added []string
	store := func(value string, ref *string) error {
		if value == "" {
			return nil
		}
		id := "sync-" + rand.Text()
		if err := keyring.Set(credentialsService, id, value); err != nil {
			return err
		}
		added = append(added, id)
		*ref = id
		return nil
	}
	committed := false
	defer func() {
		if !committed {
			for _, id := range added {
				_ = keyring.Delete(credentialsService, id)
			}
		}
	}()
	if err := store(credential, &p.KeyRef); err != nil {
		return err
	}
	if err := store(password, &p.PassRef); err != nil {
		return err
	}
	p.AutoRef = ""
	if auto {
		p.AutoRef = p.PassRef
	}
	cfg := a.cfg
	cfg.putSyncService(p)
	if err := saveSettings(cfg); err != nil {
		return err
	}
	a.applyPreferences(cfg)
	committed = true
	cfg.cleanSyncSecrets(old)
	return nil
}

func (a *workspace) syncForm(original syncPrefs) {
	saved := original.formTarget()
	kind := ui.Select(a.trOptions(syncKinds), max(0, slices.Index(syncKinds, saved.Kind))).FloatingLabel(a.tr("同步服务"))
	fields := ui.Column().FillWidth().Gap(10).Padding(2, 8, 6, 0)
	msg := ui.Text("").FillWidth().TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	feedback := func(text string, bad bool) {
		color := a.cfg.colorTheme().Text
		if bad {
			color = a.cfg.colorTheme().Danger
		}
		msg.SetText(a.tr(text)).TextColor(color).Hidden(text == "")
	}
	cancelButton := ui.Button(a.tr("取消"), a.doc.CloseDialog)
	test := ui.Button(a.tr("测试连接"), nil)
	submit := ui.PrimaryButton(a.tr("保存"), nil)
	footer := ui.Row(test, ui.Box().Grow(1), cancelButton, submit).Gap(8).FillWidth()
	body := ui.Column(kind, ui.ScrollView(fields).Grow(1).FillWidth(), msg, footer).Gap(10).FillWidth().Grow(1)
	panel := ui.Dialog(a.tr("配置同步服务"), body).Width(590).Height(632)
	var stop context.CancelFunc
	show := func(i int) {
		if stop != nil {
			stop()
		}
		ctx, cancel := context.WithCancel(a.connectionContext())
		stop = cancel
		current := syncKinds[i]
		p := syncPrefs{Kind: current}
		if saved.Kind == current {
			p = saved
		}
		if current == baiduDrive && p.User == "" && p.URL == "" {
			// Profiles from the removed sign-in method have no OAuth app credentials.
			p.KeyRef, p.PassRef, p.Account, p.File = "", "", "", ""
		}
		input := func(label, value, hint string) *ui.Element {
			return ui.TextInput(value).FloatingLabel(a.tr(label)).Placeholder(a.tr(hint)).FillWidth()
		}
		secret := func(label, hint string) (*ui.Element, *ui.Element) {
			field := input(label, "", hint).Password(true).Grow(1)
			hidden := true
			reveal := iconButton("eye", a.tr("显示或隐藏密码"), func() { hidden = !hidden; field.Password(hidden) })
			return field, ui.InputGroup(field, nil, reveal).FillWidth()
		}
		endpointLabel, endpointHint := "服务器地址", "https://dav.example.com/dav"
		fileLabel, fileDefault := "文件", defaultRemoteFile
		userLabel, keyLabel := "用户", "密码"
		apiHint := "https://api.github.com"
		switch current {
		case "S3":
			endpointLabel, endpointHint = "端点", "https://s3.us-east-1.amazonaws.com"
			fileLabel, userLabel, keyLabel = "对象键", "访问密钥ID", "访问密钥"
		case "Gitea", "GitLab":
			endpointLabel, endpointHint = "服务器地址（可选）", (syncPrefs{Kind: current}).repositoryServer()
			fileLabel, keyLabel = "文件路径", "访问令牌"
		case googleDrive, oneDrive, baiduDrive, "SSH", "SFTP", "FTP":
			fileLabel, fileDefault = "文件名", defaultDriveFile
		case "GitHub Gist", "Gitee":
			fileLabel, fileDefault, keyLabel = "文件名", defaultSnippetFile, "访问令牌"
			if current == "Gitee" {
				apiHint = "https://gitee.com/api/v5"
			}
		}
		endpoint := input(endpointLabel, p.Endpoint, endpointHint)
		if p.File == "" && !p.isFileServer() {
			p.File = fileDefault
		}
		proxy := input("代理地址（可选）", p.Proxy, "socks5://127.0.0.1:3066")
		modes := []string{"代理", a.tr("优先直连")}
		if a.cfg.language() == "en" {
			modes[0] = "Proxy"
		}
		mode := ui.Select(modes, 0).FloatingLabel(a.tr("连接方式")).Width(144)
		if p.PreferDirect {
			mode.SetSelected(1)
		}
		route := func() syncPrefs {
			return syncPrefs{ID: original.ID, Kind: current, Proxy: strings.TrimSpace(proxy.Text()), PreferDirect: mode.Selected() == 1}
		}
		fileValue := p.File
		var directory, drivePathFields, serverFields *ui.Element
		var readServer func() (Profile, string, error)
		if p.isFileServer() {
			dir, name := path.Split(p.File)
			dir, fileValue = strings.TrimSuffix(dir, "/"), name
			if dir == "" {
				dir = defaultDriveDirectory
			}
			if fileValue == "" {
				fileValue = fileDefault
			}
			directory = input("文件目录", dir, defaultDriveDirectory).PersistentPlaceholder(true)
			serverFields, readServer = a.syncFileFields(p, feedback)
		} else if p.isDrive() || current == baiduDrive {
			dir, name := path.Split(p.File)
			dir, fileValue = strings.TrimSuffix(dir, "/"), name
			if dir == "" {
				switch {
				case current != googleDrive && p.ID == "":
					dir = defaultDriveDirectory
				case current != googleDrive || p.GoogleVisible:
					dir = "/"
				}
			}
			directory = input("文件目录", dir, defaultDriveDirectory).PersistentPlaceholder(true)
		}
		file := input(fileLabel, fileValue, fileDefault)
		if directory != nil {
			drivePathFields = ui.Row(directory.Grow(1), file.Grow(1)).Gap(10).FillWidth()
		}
		user := input(userLabel, p.User, "")
		if current == "S3" && p.Region == "" {
			p.Region = "us-east-1"
		}
		region := input("区域", p.Region, "us-east-1")
		bucket := input("存储桶", p.Bucket, "")
		pathStyle := ui.Switch(a.tr("路径式寻址"), !p.VirtualHost)
		httpSwitch := ui.Switch(a.tr("允许不安全的远程HTTP"), p.AllowHTTP)
		httpHint := ui.Text(a.tr("HTTP会明文传输登录凭据，仅在可信网络中启用。")).FontSize(12).Muted().FillWidth()
		hint := ""
		if p.KeyRef != "" {
			hint = "留空保留已保存的凭据"
		}
		key, keyRow := secret(keyLabel, hint)
		key.PersistentPlaceholder(p.KeyRef != "")
		pass := a.secretEditor(input("备份密码", "", "").Grow(1), "显示密码", "隐藏密码")
		pass.bindKeyring(a, func(message string) { feedback(message, true) })
		pass.savedRef(p.PassRef, a.tr("至少8个字符"))
		passRow := pass.row
		api := input("API地址（可选）", p.API, apiHint)
		id := input("代码片段ID（可选）", p.URL, "").Grow(1)
		repo := input("仓库", p.URL, "owner/sshsail-backup")
		var driveFields *ui.Element
		var readDrive func(*syncPrefs) string
		if p.isDrive() || current == baiduDrive {
			clientLabel, secretLabel := "OAuth客户端ID", "OAuth客户端密钥"
			var appName *ui.Element
			if current == baiduDrive {
				clientLabel, secretLabel = "AppKey", "SecretKey"
				appName = input("应用名称", p.URL, "")
			}
			clientID := input(clientLabel, p.User, "")
			clientSecret, secretRow := secret(secretLabel, hint)
			clientSecret.PersistentPlaceholder(p.KeyRef != "")
			driveFields, readDrive = a.driveLoginFields(ctx, p, clientID, clientSecret, secretRow, appName, route, func() bool { return a.currentDialog() == panel && !a.isLocked() }, feedback)
		}
		cli := ui.Switch(a.tr("使用GitHub CLI登录"), current == "GitHub Gist" && saved.Kind == current && p.KeyRef == "")
		cli.OnToggle(func(on bool) { keyRow.Hidden(on) })
		if current == "GitHub Gist" {
			keyRow.Hidden(cli.Checked())
		}
		create := iconButton("file-add", a.tr("创建私密代码片段"), nil)
		idRow := ui.InputGroup(id, nil, create).FillWidth()
		get := func() (syncPrefs, string, error) {
			q := route()
			q.File = strings.TrimSpace(file.Text())
			if q.File == "" {
				q.File = fileDefault
			}
			token := key.Text()
			if q.isFileServer() {
				q.Proxy, q.PreferDirect = "", false
				dir := strings.TrimSpace(directory.Text())
				if dir == "" {
					dir = defaultDriveDirectory
				}
				q.File = dir + "/" + q.File
				server, login, err := readServer()
				q.Server = server
				q.PassRef = p.PassRef
				if q.Server.Name == "" && p.Server.Name == "" && q.Server.Credential == "" && p.Server.Credential == "" &&
					sharedAllowed(q.Kind, q.Server.Auth) && sameAccount(q.Server, p.Server) {
					q.KeyRef = p.KeyRef
				}
				return q, login, err
			}
			if q.isDrive() || q.Kind == baiduDrive {
				token = readDrive(&q)
				dir := strings.TrimSpace(directory.Text())
				if dir == "" && (q.Kind != googleDrive || q.GoogleVisible) {
					dir = defaultDriveDirectory
				}
				if dir = strings.Trim(dir, "/"); dir != "" {
					q.File = dir + "/" + q.File
				}
				return q, token, nil
			} else if q.isRepository() {
				q.Endpoint = strings.TrimSpace(endpoint.Text())
				q.URL = strings.TrimSpace(repo.Text())
			} else if q.isSnippet() {
				q.URL, q.API = strings.TrimSpace(id.Text()), strings.TrimSpace(api.Text())
				if current == "GitHub Gist" && cli.Checked() {
					token = ""
				}
			} else {
				q.Endpoint, q.User, q.AllowHTTP = strings.TrimSpace(endpoint.Text()), strings.TrimSpace(user.Text()), httpSwitch.Checked()
				if current == "S3" {
					q.Bucket, q.Region, q.VirtualHost = strings.TrimSpace(bucket.Text()), strings.TrimSpace(region.Text()), !pathStyle.Checked()
					if q.Region == "" {
						q.Region = "us-east-1"
					}
				}
			}
			// Never forward a stored credential after changing servers or accounts.
			if saved.Kind == current && saved.API == q.API && saved.Endpoint == q.Endpoint && saved.User == q.User {
				q.PassRef = p.PassRef
				if current != "GitHub Gist" || !cli.Checked() {
					q.KeyRef = p.KeyRef
				}
			}
			return q, token, nil
		}
		valid := func(q *syncPrefs, token string, requirePass bool) error {
			if directory != nil && strings.ContainsAny(file.Text(), "/\\") {
				return errors.New("请输入有效的文件名")
			}
			if q.describesObjectURL() {
				if err := q.buildObjectURL(); err != nil {
					return err
				}
			}
			if err := q.validate(); err != nil {
				return err
			}
			if token == "" && q.KeyRef == "" {
				if q.isDrive() || q.Kind == baiduDrive {
					return errors.New("请先授权云盘账号")
				}
				if current == "S3" {
					return errors.New("请输入访问密钥")
				}
				if (q.isRepository() || q.isSnippet()) && !(current == "GitHub Gist" && cli.Checked()) {
					return errors.New("请输入访问令牌")
				}
			}
			if requirePass && (pass.replacement() != "" || q.PassRef == "") && utf8.RuneCountInString(pass.replacement()) < 8 {
				return errors.New("备份密码至少需要8个字符")
			}
			return nil
		}
		live := func() bool { return ctx.Err() == nil && a.currentDialog() == panel && !a.isLocked() }
		create.OnClick(func() {
			q, token, formErr := get()
			if formErr != nil {
				feedback(formErr.Error(), true)
				return
			}
			if err := q.validate(); err != nil {
				feedback(err.Error(), true)
				return
			}
			if token == "" && q.KeyRef == "" && !(current == "GitHub Gist" && cli.Checked()) {
				feedback("请输入访问令牌", true)
				return
			}
			create.Busy(true).Disabled(true)
			keyAtRequest, cliAtRequest := token, cli.Checked()
			feedback("", false)
			go func() {
				token, err := q.credential(token)
				var result string
				if err == nil {
					result, err = createSnippet(ctx, q, token)
				}
				a.post(func() {
					if !live() {
						return
					}
					create.Busy(false).Disabled(false)
					now, auth, _ := get()
					if now.Proxy != q.Proxy || now.PreferDirect != q.PreferDirect || now.API != q.API || now.KeyRef != q.KeyRef || now.URL != q.URL || auth != keyAtRequest || cli.Checked() != cliAtRequest {
						return
					}
					if err != nil {
						logBackupFailure("configure", "create-target", q.Kind, err)
						feedback(err.Error(), true)
						return
					}
					id.SetText(result)
					feedback("", false)
				})
			}()
		})
		test.OnClick(func() {
			q, token, formErr := get()
			if formErr != nil {
				feedback(a.syncTestResult(formErr), true)
				return
			}
			testedFields := q
			if err := valid(&q, token, false); err != nil {
				feedback(a.syncTestResult(err), true)
				return
			}
			test.Busy(true).Disabled(true)
			feedback("", false)
			go func() {
				err := testSyncTarget(a.syncTestContext(ctx, q), q, token)
				a.post(func() {
					if !live() {
						return
					}
					test.Busy(false).Disabled(false)
					if now, auth, _ := get(); now != testedFields || auth != token {
						feedback("", false)
						return
					}
					feedback(a.syncTestResult(err), err != nil)
				})
			}()
		})
		// Keep the existing blank-address shortcut for stopping the active service.
		stopSync := func() bool {
			return original.ID != "" && original.ID == a.cfg.ActiveSyncID && saved.Kind == current &&
				(p.describesObjectURL() && strings.TrimSpace(endpoint.Text()) == "" || p.isRepository() && strings.TrimSpace(repo.Text()) == "")
		}
		updateSubmit := func(string) {
			label := "保存"
			if stopSync() {
				label = "停止同步"
			}
			submit.SetText(a.tr(label))
		}
		updateSubmit("")
		endpoint.OnChange(updateSubmit)
		repo.OnChange(updateSubmit)
		submit.OnClick(func() {
			if a.backupBusy || (original.ID != "" && a.cfg.syncService(original.ID) != original) {
				feedback("同步服务已更改，请重试", true)
				return
			}
			if stopSync() {
				cfg := a.cfg
				cfg.ActiveSyncID = ""
				if !a.savePreferences(cfg) {
					return
				}
				a.doc.CloseDialog()
				a.backupPage()
				return
			}
			q, token, formErr := get()
			if formErr != nil {
				feedback(formErr.Error(), true)
				return
			}
			if err := valid(&q, token, true); err != nil {
				feedback(err.Error(), true)
				return
			}
			if err := a.persistSync(q, token, pass.replacement(), saved.AutoRef != "" && q.PassRef != ""); err != nil {
				logBackupFailure("configure", "save-config", q.Kind, err)
				feedback(err.Error(), true)
				return
			}
			a.doc.CloseDialog()
			a.backupPage()
		})
		feedback("", false)
		test.Busy(false).Disabled(false)
		switch current {
		case "WebDAV":
			intro := ui.Text(a.tr("备份在本机加密。测试连接时会检查登录并创建所需的子目录。")).Muted().FillWidth()
			fields.Children(intro, endpoint, user, keyRow, file, passRow, ui.Column(httpSwitch, httpHint).FillWidth().Gap(3))
		case "S3":
			location := ui.Row(region.Grow(1), bucket.Grow(1)).Gap(10).FillWidth()
			login := ui.Row(user.Grow(1), keyRow.Grow(1)).Gap(10).FillWidth()
			options := ui.Row(pathStyle, httpSwitch).Gap(24).FillWidth()
			fields.Children(endpoint, location, file, login, passRow, options, httpHint)
		case "Gitea", "GitLab":
			help := "加密备份保存到已有的私密仓库，每次更新都会提交到默认分支。令牌需要write:repository权限。"
			if current == "GitLab" {
				help = "加密备份保存到已有的私密项目，每次更新都会提交到默认分支。使用具有api权限的项目访问令牌。"
			}
			fields.Children(ui.Text(a.tr(help)).Muted().FillWidth(), keyRow, endpoint, repo, file, passRow)
		case googleDrive, oneDrive, baiduDrive:
			fields.Children(driveFields, drivePathFields, passRow)
		case "SSH", "SFTP", "FTP":
			fields.Children(serverFields, drivePathFields, passRow)
		default:
			intro := ui.Text(a.tr("备份在本机加密。代码片段ID留空时，首次同步会创建私密代码片段。")).Muted().FillWidth()
			items := []*ui.Element{intro}
			if current == "GitHub Gist" {
				items = append(items, cli)
			}
			fields.Children(append(items, keyRow, idRow, file, api, passRow)...)
		}
		if !p.isFileServer() {
			fields.Append(ui.Row(proxy.Grow(1), mode).Gap(10).FillWidth())
		}
	}
	kind.OnSelect(show)
	show(kind.Selected())
	a.showDialog(panel, func() { stop() })
}
