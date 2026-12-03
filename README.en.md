# SshSail

[简体中文](README.md) · **English**

SshSail is a very lightweight native desktop terminal. The Ubuntu amd64 installer is about 7 MiB. It brings local terminals, remote hosts and file transfers into one window. Switch between SSH sessions in tabs, browse server files or read notes alongside the terminal, and connect to remote desktops over RDP or VNC.

## Download and install

Choose a package for your system and processor from [GitHub Releases](https://github.com/zatxm/sshsail/releases). Most Intel and AMD computers use `amd64` or `x86_64`. ARM computers use `arm64` or `aarch64`. On a Mac, check **About This Mac** and choose `arm64` for Apple silicon or `amd64` for Intel.

| System | File | How to install |
| --- | --- | --- |
| Ubuntu, Debian, Linux Mint | `.deb` | In your downloads folder, run `sudo apt install ./filename.deb` |
| Fedora, openSUSE | `.rpm` | Run `sudo dnf install ./filename.rpm` or `sudo zypper install ./filename.rpm` |
| Arch Linux and derivatives | `.pkg.tar.zst` | Run `sudo pacman -U ./filename.pkg.tar.zst` |
| Other Linux desktops | `-linux-…tar.gz` | Extract the archive and run `./bin/sshsail` from its folder. Run `./install.sh` to add SshSail to the applications menu |
| Windows | `-windows-…-setup.exe` | Run the installer and choose where to store the program and your data |
| macOS | `-macos-….pkg` | Open the installer and launch SshSail from Applications |

Linux supports native Wayland and X11. In a Wayland session SshSail uses native Wayland by default, which keeps text sharp at fractional scaling. To use X11 instead, choose **Settings → General → Display backend**; the change applies after a restart. Native Wayland needs libwayland-client and libxkbcommon; without them SshSail falls back to X11 or XWayland. For the portable archive, install the X11 and XRender libraries, Fontconfig, the OpenSSH client, xdg-utils and Zenity using your system's package manager. To remove a per-user installation made with `install.sh`, run `./uninstall.sh` from the extracted folder.

The Windows installer is unsigned and the macOS package is not notarized by Apple. The release includes `SHA256SUMS` if you want to verify your download.

## Connect for the first time

The interface starts in Simplified Chinese. To switch to English, click the settings gear at the lower left, open **通用** (General) and choose **English** under **语言** (Language).

1. Launch SshSail. Linux and macOS open a local terminal. Windows opens an empty workspace. Click **＋** in the tab bar to open a local terminal at any time.
2. Open **Hosts** in the sidebar and click **＋** next to the host list. Choose a protocol and enter a name, address and port. For SSH, choose a username and an authentication method such as a password or private key.
3. Choose **Save and connect**. Next time, double-click the host to reconnect. On your first SSH connection, verify the server's host key fingerprint with its administrator.
4. To transfer files, click **Open SFTP** at the bottom of an SSH session. The file browser opens alongside the terminal. Double-click folders, upload from the toolbar, and right-click an item to download it. For a file-only connection, create an FTP or SFTP host and double-click it to open its directory.

SshSail also supports Telnet, serial ports, Mosh, VNC and RDP. Mosh requires `mosh-server` and the appropriate UDP ports on the remote host. Import or generate private keys in the **Keychain**, then select a key when setting up a host. To reuse one login across several hosts, add a shared credential under **Settings → Security**.

Encrypted OpenSSH and PuTTY keys usually expose their SHA256 fingerprints before unlocking. A file reference shows **Unlock required** when its public key is encrypted, as with encrypted PKCS#8 or traditional encrypted PEM. Import it into the Keychain with its passphrase to see its fingerprint.

## Everyday tasks

| To | How |
| --- | --- |
| Organize tabs | Double-click a local tab title to rename it. Clear the title to show the directory or running command again. Closing the last tab leaves the window open |
| Reuse commands | Save frequently used commands in groups under **Quick commands** and send them from the session toolbar. Turn off immediate execution to edit a command before pressing Enter |
| Keep notes for a host | Create a Markdown note under **Notes** and link it to a host or the local terminal from its menu. Open Notes from the session toolbar and select a linked note from the list on the right. Use the pencil beside the title or body to edit it. Changes are saved automatically. Use the back button to choose another note |
| Record or replay a terminal | Start or stop a recording from the session toolbar and replay it from Settings. Recordings include terminal input and output, including passwords typed without an echo. Check the contents before sharing |
| Adjust the interface | In **Settings → General**, choose English, Simplified Chinese or Traditional Chinese and a light or dark theme. In **Terminal**, adjust colors, font, spacing and cursor. In **Keyboard shortcuts**, change the key bindings |
| Chat with AI | Add a provider and select a model under **Settings → AI**, then open chat from the sidebar. Ask a question directly, or choose a session and add context |
| Connect an external tool | In **Settings → MCP**, choose what to share, set access permissions and copy the configuration for your client. The same page links to the tool call history |

For Antigravity, select **Antigravity** under **Settings → MCP → Client configuration** and copy the configuration. Open the raw configuration in Antigravity’s MCP settings and merge the `sshsail` entry into `mcpServers`. Use HTTP or the stdio bridge for open sessions. Choose standalone stdio for read-only access to the shared host directory.

Drag a text selection to the top or bottom of the terminal to keep scrolling. Press `Ctrl+Shift+A` to select the retained terminal text. Right-click to copy or paste.

## Your data and backups

By default, hosts, notes and logs are stored in `~/.sshsail` on Linux and macOS and in `%USERPROFILE%\.sshsail` on Windows. To choose another app or data location on macOS, quit SshSail, use **Finder → Go → Go to Folder** to open `/Applications/SshSail.app/Contents/Helpers`, and run the setup assistant there.

Open **Settings → Backup and sync** to export an encrypted backup or restore one on another computer. Choose whether to include login credentials and managed private keys, and keep your backup password. For ongoing sync, choose WebDAV, S3, GitHub Gist, Gitee, Gitea, GitLab, Google Drive or OneDrive. You can save multiple services. Open a service’s **More** menu to test it or back up to it. Automatic sync, **Sync now** and **Restore from cloud** use the service marked **Enabled**. To replace its cloud backup with the selected data from this device, choose **Overwrite cloud backup** under **Sync actions**, check the target, and confirm.

If you need to troubleshoot a connection, the log file is `sshsail.log` in your data folder.
