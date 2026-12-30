package mobile

import (
	"context"
	"crypto/rand"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

func (a *phone) syncForm(original config) {
	types := app.SyncKinds()
	base := original.target()
	selectKind := ui.Select(types, max(0, slices.Index(types, base.Kind))).FloatingLabel("同步服务").FillWidth().Height(46).Disabled(base.Kind != "")
	body := col().Gap(17)
	render := func(i int) {
		kind := types[i]
		cfg := original
		p := base
		if p.Kind == "" {
			p = app.SyncTarget{Kind: kind, ID: rand.Text()}
		}
		fileMode := kind == "SSH" || kind == "SFTP" || kind == "FTP"
		drive := kind == "Google Drive" || kind == "OneDrive" || kind == "百度网盘"
		snippet := kind == "GitHub Gist" || kind == "Gitee"
		repo := kind == "GitLab" || kind == "Gitea"
		fullDAV := kind == "WebDAV" && p.Endpoint == "" && p.URL != ""
		dirs := p.Directories()
		dir := "SshSail"
		if p.File == "" {
			p.File = "sshsail-backup.ssbak"
			if snippet {
				p.File += ".b64"
			}
		} else if dirs {
			dir, p.File = path.Split(p.File)
			dir = strings.TrimSuffix(dir, "/")
		}
		routeIDs := []string{"", "proxy", "direct-first"}
		route := ui.Select([]string{"直连", "代理", "优化直连"}, max(0, slices.Index(routeIDs, p.Connection))).FloatingLabel("连接方式").Height(46).FillWidth()
		endpoint := field("服务地址", p.Endpoint)
		url := field("文件地址", p.URL)
		user := field("用户名", p.User)
		secret := field("密码", cfg.Password).Password(true)
		pass := field("备份密码（至少 8 个字符）", cfg.Pass).Password(true)
		folder := field("文件目录", dir)
		file := field("文件名", p.File)
		region := field("区域", p.Region)
		bucket := field("存储桶", p.Bucket)
		hostMode := ui.Switch("虚拟主机模式", p.VirtualHost)
		allowHTTP := ui.Switch("允许 HTTP", p.AllowHTTP)
		addr := field("主机地址", p.Server.Address)
		if p.Server.Port == 0 {
			p.Server.Port = 22
			if kind == "FTP" {
				p.Server.Port = 21
			}
		}
		port := field("端口", strconv.Itoa(p.Server.Port)).Width(88)
		hosts := []string{"手动输入"}
		for _, name := range keys(a.Items, "host") {
			h := get[host](a.Items, "host/"+name)
			if h.Protocol == kind || kind == "SFTP" && h.Protocol == "SSH" {
				hosts = append(hosts, name)
			}
		}
		if cfg.HostName != "" && !slices.Contains(hosts, cfg.HostName) {
			hosts = append(hosts, cfg.HostName)
		}
		saved := ui.Select(hosts, max(0, slices.Index(hosts, cfg.HostName))).FloatingLabel("已有主机").Height(46).FillWidth()
		ids := append([]string{""}, keys(a.Items, "identity")...)
		labels := []string{"不使用私钥"}
		for _, id := range ids[1:] {
			labels = append(labels, get[backup.Identity](a.Items, "identity/"+id).Name)
		}
		identity := ui.Select(labels, max(0, slices.Index(ids, cfg.KeyID))).FloatingLabel("私钥").FillWidth().Height(46)
		login := cfg.Password
		account := hint("")
		if p.Account != "" {
			account.TextColor(green).SetText("已授权 · " + p.Account)
		} else {
			account.TextColor(muted).SetText("尚未授权")
		}
		auth := button("授权", nil)
		fields := []*ui.Element{}
		switch {
		case fileMode:
			user.SetText(p.Server.User)
			manual := col(row(addr.Grow(1), port), user, identity.Hidden(kind == "FTP")).Gap(17).Hidden(saved.Selected() != 0)
			saved.OnSelect(func(j int) { manual.Hidden(j != 0); secret.SetText("") })
			fields = append(fields, saved, manual, secret.FloatingLabel("密码（可沿用主机凭据）"))
		case drive:
			secret.SetText("")
			if kind == "百度网盘" {
				fields = append(fields, url.FloatingLabel("应用名称"), user.FloatingLabel("AppKey"), secret.FloatingLabel("SecretKey"))
			} else {
				fields = append(fields, user.FloatingLabel("OAuth 客户端 ID"))
				if kind == "Google Drive" {
					fields = append(fields, secret.FloatingLabel("OAuth 客户端密钥"))
				}
			}
			invalidate := func(string) { login = ""; p.Account = ""; account.TextColor(muted).SetText("尚未授权") }
			user.OnChange(invalidate)
			secret.OnChange(invalidate)
			url.OnChange(invalidate)
			fields = append(fields, row(account.Grow(1), auth))
		case snippet:
			fields = append(fields, url.FloatingLabel("代码片段 ID（留空自动创建）"), secret.FloatingLabel("访问令牌"))
		case repo:
			if p.Endpoint == "" {
				endpoint.SetText("https://" + strings.ToLower(kind) + ".com")
			}
			fields = append(fields, endpoint, url.FloatingLabel("仓库路径（用户名/仓库）"), secret.FloatingLabel("访问令牌"))
		case kind == "S3":
			fields = append(fields, endpoint, bucket, region, user.FloatingLabel("访问密钥 ID"), secret.FloatingLabel("访问密钥"), hostMode, allowHTTP)
		default:
			if fullDAV {
				fields = append(fields, url)
			} else {
				fields = append(fields, endpoint)
			}
			fields = append(fields, user, secret, allowHTTP)
		}
		if dirs {
			fields = append(fields, folder)
		}
		if !fullDAV {
			if !dirs && !snippet {
				file.FloatingLabel("文件路径")
			}
			fields = append(fields, file)
		}
		fields = append(fields, pass, route)
		for _, control := range []*ui.Element{endpoint, addr, port, user, url} {
			if !drive {
				control.OnChange(func(string) { secret.SetText("") })
			}
		}
		read := func() (config, error) {
			t := p
			t.Connection = routeIDs[route.Selected()]
			t = t.WithRoute(a.Proxy)
			t.URL, t.Endpoint, t.User = strings.TrimSpace(url.Text()), strings.TrimSpace(endpoint.Text()), strings.TrimSpace(user.Text())
			t.File = strings.TrimSpace(file.Text())
			t.AllowHTTP = allowHTTP.Checked()
			if fullDAV {
				t.File = ""
			}
			if dirs {
				d := strings.Trim(strings.TrimSpace(folder.Text()), "/")
				if d == "" {
					d = "SshSail"
				}
				t.File = d + "/" + t.File
			}
			out := config{Password: secret.Text(), Pass: pass.Text()}
			if fileMode {
				t.Server = app.Profile{Protocol: kind, Address: strings.TrimSpace(addr.Text()), User: t.User, Auth: "auto"}
				t.Server.Port, _ = strconv.Atoi(port.Text())
				t.User = ""
				if j := saved.Selected(); j > 0 {
					out.HostName = hosts[j]
					h := get[host](a.Items, "host/"+out.HostName)
					if h.Name == "" {
						return config{}, errors.New("找不到已选主机，请重新选择")
					}
					if cfg.HostName == h.Name && (h.User != p.Server.User || h.Address != p.Server.Address || h.Port != p.Server.Port) && cfg.Password != "" && out.Password == cfg.Password {
						return config{}, errors.New("主机已更改，请清除旧密码或重新选择主机")
					}
					t.Server.User, t.Server.Address, t.Server.Port, t.Server.Protocol = h.User, h.Address, h.Port, h.Protocol
				} else if kind != "FTP" {
					out.KeyID = ids[identity.Selected()]
				}
			}
			if drive {
				out.Password = login
				// Testing an existing service can rotate its refresh token before Save.
				if login != "" && login == original.Password {
					for _, saved := range append(slices.Clone(a.Others), a.Sync) {
						if saved.target().ID == t.ID {
							out.Password = saved.Password
							break
						}
					}
				}
			}
			if kind == "S3" {
				t.Region, t.Bucket, t.VirtualHost = strings.TrimSpace(region.Text()), strings.TrimSpace(bucket.Text()), hostMode.Checked()
			}
			err := t.Prepare()
			out.Target = t
			return out, err
		}
		auth.OnClick(func() {
			c, e := read()
			if e != nil {
				a.fail(e)
				return
			}
			key := secret.Text()
			type grant struct{ token, account string }
			task(a, "请在浏览器中完成授权…", body, func(ctx context.Context) (grant, error) {
				token, id, err := c.Target.Authorize(ctx, key, func(target string) error {
					if a.browse == nil || !a.browse(target) {
						return errors.New("无法打开浏览器")
					}
					return nil
				})
				return grant{token, id}, err
			}, func(g grant) {
				login, p.Account = g.token, g.account
				account.TextColor(green).SetText("已授权 · " + g.account)
			})
		})
		save := func() {
			if a.syncing || a.busy {
				return
			}
			c, e := read()
			if e != nil {
				a.fail(e)
				return
			}
			if drive && login == "" {
				a.fail(errors.New("请先授权"))
				return
			}
			if len([]rune(c.Pass)) < 8 {
				a.fail(errors.New("备份密码至少需要 8 个字符"))
				return
			}
			commit := func(c config) {
				s := a.state
				s.Scope = s.scope()
				if j := slices.IndexFunc(s.Others, func(x config) bool { return x.target().ID == c.Target.ID }); j >= 0 {
					s.Others = slices.Clone(s.Others)
					s.Others[j] = c
				} else if s.Sync.target().Kind != "" && base.Kind == "" {
					s.Others = append(slices.Clone(s.Others), c)
				} else {
					s.activate(c)
				}
				if a.save(s) {
					a.backups()
				}
			}
			if snippet && c.Target.URL == "" {
				task(a, "正在创建私有代码片段…", body, func(ctx context.Context) (string, error) { return c.Target.CreateSnippet(ctx, c.Password) }, func(id string) { c.Target.URL = id; commit(c) })
				return
			}
			commit(c)
		}
		test := func() {
			c, e := read()
			if e != nil {
				a.fail(e)
				return
			}
			if drive && login == "" {
				a.fail(errors.New("请先授权"))
				return
			}
			if drive && login == original.Password {
				a.runCloud("test", c)
				return
			}
			items, proxy := a.Items, a.Proxy
			task(a, "正在测试连接…", body, func(ctx context.Context) (string, error) {
				client := cloudClient{s: state{Items: items, Sync: c, Proxy: proxy}, trust: a.syncTrustPath(c), challenge: func(text string) error { return a.ask(ctx, "请核实备份主机指纹", text, "信任并保存") }}
				_, err := client.transfer(ctx, "test")
				return client.s.Sync.Password, err
			}, func(value string) {
				if drive {
					login = value
				}
				a.success("连接成功")
			})
		}
		body.Children(append(fields, row(button("测试连接", test).Grow(1), primary("保存", save).Grow(1)))...)
	}
	selectKind.OnSelect(render)
	render(selectKind.Selected())
	a.show("配置同步服务", a.backups, scroll(tile(selectKind, body).Gap(17)))
}
