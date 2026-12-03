# SshSail

**简体中文** · [English](README.en.md)

SshSail是一款非常轻量的原生桌面终端，Ubuntu的amd64安装包约7MiB。它把本地终端、远程主机和文件传输放在同一个窗口里。你可以用标签页切换SSH会话，在旁边浏览服务器文件或查看笔记，也可以通过RDP和VNC操作远程桌面。

## 下载与安装

在[GitHub Releases](https://github.com/zatxm/sshsail/releases)下载与你的系统和处理器匹配的安装包。Intel或AMD电脑一般选`amd64`或`x86_64`，ARM电脑选`arm64`或`aarch64`。在Mac的“关于本机”中，“芯片”显示Apple M系列就选`arm64`，显示Intel就选`amd64`。

| 系统 | 选择的文件 | 安装方法 |
| --- | --- | --- |
| Ubuntu、Debian、Linux Mint | `.deb` | 在下载目录运行`sudo apt install ./文件名.deb` |
| Fedora、openSUSE | `.rpm` | 运行`sudo dnf install ./文件名.rpm`或`sudo zypper install ./文件名.rpm` |
| Arch Linux及其衍生版 | `.pkg.tar.zst` | 运行`sudo pacman -U ./文件名.pkg.tar.zst` |
| 其他Linux桌面 | `-linux-…tar.gz` | 解压后进入文件夹，双击或运行`./bin/sshsail`。需要添加到应用菜单时运行`./install.sh` |
| Windows | `-windows-…-setup.exe` | 双击安装，按向导选择程序目录和用户数据目录 |
| macOS | `-macos-….pkg` | 双击安装，再从“应用程序”打开SshSail |

Linux桌面支持原生Wayland和X11。默认在Wayland会话中使用原生Wayland，分数缩放下文字更清晰；可在**设置→通用→显示后端**改为X11，重启后生效。原生Wayland需要libwayland-client和libxkbcommon，缺少时自动改用X11或XWayland。若使用通用压缩包，请通过系统的软件管理器安装X11、XRender、Fontconfig、OpenSSH客户端、xdg-utils和Zenity。用`install.sh`安装的版本可在解压目录运行`./uninstall.sh`卸载。

当前的Windows安装程序没有代码签名，macOS安装包尚未经过Apple公证。发行页面的`SHA256SUMS`可用于核对下载文件。

## 第一次连接

界面默认使用简体中文。若要切换语言，请点击左下角的设置齿轮，在**通用→语言**中选择。

1. 打开SshSail。Linux和macOS会自动打开本地终端，Windows从空工作区开始。点击顶部的**＋**可随时新建本地终端。
2. 点击左侧**主机**，再点击“主机连接”旁的**＋**。选择协议，填写名称、地址和端口。SSH连接还可以选择用户名、密码或私钥。
3. 点击**保存并连接**。以后双击主机名称即可连接。首次SSH连接时，请先向管理员核对服务器的主机指纹。
4. 需要传文件时，点击SSH会话底部的**打开SFTP**。文件列表出现在控制面板内，终端仍可操作。双击文件夹进入，使用工具栏上传，用右键菜单下载。只需管理文件时，也可以新建FTP或SFTP主机，双击直接打开目录。

SshSail还支持Telnet、串口、Mosh、VNC和RDP。连接Mosh主机时，远端需要安装`mosh-server`并允许相应的UDP流量。私钥可在**密钥链**中导入或生成，再分配给主机。多台主机共用账号时，可在**设置→安全**添加共享登录凭证。

加密的OpenSSH和PuTTY私钥通常可直接显示SHA256指纹。加密PKCS#8和传统加密PEM文件若只能在解密后读取公钥，文件引用会显示“需解锁”。在密钥链中用原口令导入后，即可查看该私钥的指纹。

## 日常使用

| 我想做什么 | 在哪里操作 |
| --- | --- |
| 整理会话 | 双击本地标签标题可改名，清空即可恢复显示当前目录或命令。关闭最后一个标签后，窗口仍然保留 |
| 重用命令 | 在**快捷命令**中按分组保存常用命令，再从会话底部选择发送。关闭“立即执行”可先修改再回车 |
| 记下某台主机的操作步骤 | 在**笔记**中新建Markdown笔记，通过“更多→关联”选择主机或本地终端。点击会话底部的笔记按钮，在右侧列表选择要看的笔记。点标题或正文旁的铅笔编辑，修改自动保存。用返回按钮切换笔记 |
| 录制与回放 | 从会话底部开始或停止录制，在**设置→查看录制**回放。录制会保存终端输入和输出，包括没有回显的密码，分享前请确认内容 |
| 调整外观和快捷键 | 在**设置→通用**切换简体中文、繁體中文或English，以及浅色或深色主题。在**设置→终端**调整配色、字体、间距与光标。在**设置→键盘快捷键**修改按键 |
| 使用AI | 在**设置→AI**添加服务商并选择模型，从左侧打开对话。可直接提问，也可以选择会话并显式添加上下文 |
| 让其他工具访问会话 | 在**设置→MCP**选择共享范围和访问权限，复制对应的客户端配置。工具调用记录可在同一页查看 |

使用Antigravity时，在**设置→MCP→客户端配置**选择**Antigravity**并复制配置。在Antigravity的MCP设置中打开原始配置，将`sshsail`条目合并到`mcpServers`。访问当前会话可选HTTP或stdio桥接；只查看已共享的主机目录可选独立stdio。

在终端中按住鼠标左键拖到上沿或下沿可以连续滚动选文，`Ctrl+Shift+A`可全选保留的终端文本。右键可复制或粘贴。

## 数据与备份

主机、笔记和日志默认保存在Linux和macOS的`~/.sshsail`，Windows默认保存在`%USERPROFILE%\.sshsail`。在macOS上如需改选程序位置或数据目录，先退出SshSail，再从“访达→前往→前往文件夹”打开`/Applications/SshSail.app/Contents/Helpers`里的安装助手。

在**设置→备份和同步**可导出加密备份，换机后从同一页恢复。导出前可选择是否包含登录凭证和托管私钥，请妥善保存备份密码。需要多设备同步时，可选WebDAV、S3、GitHub Gist、Gitee、Gitea、GitLab、Google Drive或OneDrive。可以保存多个服务，在每个服务的“更多”菜单中测试连接或单独备份。自动同步、立即同步和从云端恢复均使用标有“已启用”的服务。要用本机数据重新建立这份备份，在“同步操作”点击“覆盖云端备份”，核对目标后确认。新的云端备份仅包含本机勾选的内容。

排查连接问题时，可在数据目录中找到`sshsail.log`。
