# SshSail

[简体中文](README.md) · **English**

SshSail is a very lightweight desktop terminal. The Ubuntu amd64 installer is about 7 MiB. Switch between local terminals and remote sessions, transfer files, use remote desktops, and take notes without leaving the window.

[LINUX DO community](https://linux.do)

## Download and install

Choose a package for your system and processor. Most Intel and AMD computers use `amd64` or `x86_64`. ARM computers use `arm64` or `aarch64`. On a Mac, check **About This Mac** and choose `arm64` for Apple silicon or `amd64` for Intel. [Download SshSail](https://github.com/zatxm/sshsail/releases/latest)

| System | File | How to install |
| --- | --- | --- |
| Ubuntu, Debian, Linux Mint | `.deb` | In your downloads folder, run `sudo apt install ./filename.deb` |
| Fedora, openSUSE | `.rpm` | Run `sudo dnf install ./filename.rpm` or `sudo zypper install ./filename.rpm` |
| Arch Linux and derivatives | `.pkg.tar.zst` | Run `sudo pacman -U ./filename.pkg.tar.zst` |
| Other Linux desktops | `-linux-…tar.gz` | Extract the archive and run `./bin/sshsail` from its folder. Run `./install.sh` to add SshSail to the applications menu |
| Windows installer | `-windows-…-setup.exe` | Run the installer to choose program and data folders and whether to create a desktop shortcut |
| Windows portable | `-windows-…-portable.zip` | Extract to a writable folder and open `SshSail.exe`. App data is stored beside it in `user-data` |
| macOS | `-macos-….pkg` | Open the installer and launch SshSail from Applications |

Move `user-data` along with the portable app. Saved passwords and private keys are encrypted for the current Windows account. Use **Backup and sync** to export and restore an encrypted backup when switching computers or accounts.

To update SshSail, go to **Settings → General → App updates** and select **Check for updates**. When automatic updates are on, SshSail checks when you turn them on, at each launch, and every 6 hours while the app is open. Choose **Update** to see the download progress. The update closes open sessions and restarts the app after installation.

## Connect for the first time

The interface starts in Simplified Chinese. To switch to English, click the settings gear at the lower left, open **通用** (General) and choose **English** under **语言** (Language).

1. Launch SshSail. Linux and macOS open a local terminal. Windows opens an empty workspace. Click **＋** in the tab bar to open a local terminal at any time.
2. Open **Hosts** in the sidebar and click **＋** next to the host list. Choose a protocol and enter a name, address and port. For SSH, choose a username and an authentication method such as a password or private key.
3. Choose **Save and connect**. Next time, double-click the host to reconnect. On your first SSH connection, verify the server's host key fingerprint with its administrator.
4. To transfer files, click **SFTP** at the bottom of an SSH session. The file browser opens in the control panel. Double-click a folder to open it, upload from the toolbar, or right-click a file to download it. For file-only access, create an FTP or SFTP host and double-click it to open its directory.

You can also connect over Telnet, serial, Mosh, VNC, RDP, or ADB. Import or generate SSH private keys in **Keys**, and open **Known hosts** from the **Hosts** header. To reuse a login across several hosts, add a shared credential under **Settings → Security**.

For Android connections, install Android SDK Platform-Tools. In an **ADB** host, detect an authorized device or enter its serial number or wireless debugging address and port. Install scrcpy to open screen mirroring when connecting.

## Everyday tasks

| To | How |
| --- | --- |
| Organize tabs | Drag tabs to reorder them, double-click a local terminal tab to rename it, or right-click a tab to close several at once. Closing the last tab leaves the window open |
| Reuse commands | Save frequently used commands in folders under **Command sets** and send them from the session toolbar. Turn off immediate execution to edit a command before pressing Enter |
| Complete commands | Turn on **Command completion** under **Settings → Terminal**. It is off by default. Use `↑` and `↓` to choose a suggestion and Enter to insert it. Press `Ctrl+Shift+Space` to toggle completion |
| Record or replay a terminal | Start or stop recording from the session toolbar and replay it under **Settings → View recordings**. Recordings include terminal input and output, including passwords that were hidden as you typed them |
| Adjust the interface | Change the language and theme under **Settings → General**. Under **Terminal**, choose an original or classic palette and adjust the font, spacing, and cursor. To change key bindings, open **Keyboard shortcuts** |
| Chat with AI | Add a provider under **Settings → AI**. In the default **App** mode, ask AI to change the theme, adjust terminal settings, or connect to a host by part of its name. Choose a host if several match. With **Full access**, AI can restart SshSail immediately, closing active sessions. Switch to **General** to talk directly to the model. Use @ to reference notes or snippets and adjust permissions and reasoning effort in chat. |
| Connect an external tool | In **Settings → AI → MCP**, choose what to share, set permissions, and copy the settings for your tool under **Client configuration** |
| Use the toolbox | Open **Toolbox** in the lower-left sidebar to convert timestamps, generate passwords, format JSON or XML, test regular expressions, and read QR codes. You can select and copy the results |

Use `Ctrl+Tab` and `Ctrl+Shift+Tab` to move between tabs, or `Ctrl+1` through `Ctrl+9` to jump to a tab. To select text across several screens, drag to the top or bottom of the terminal and keep holding. `Ctrl+Shift+A` selects all retained terminal text.

## Use notebooks

1. Choose **Notes** in the sidebar, then **Open notebooks** to edit in the **Notebooks** tab. Organize your notes into notebooks, sections, and pages. Use the search box in the control panel to find notes by title or contents.
2. Click an empty spot on the page to start typing. While editing, use the toolbar to insert code blocks, tasks, images, or files at the caret. Press `Ctrl+V` (`⌘V` on Mac) to paste text or a screenshot. Use the handle at the top of a block to move it, or drag the right edge to resize it. Text wraps automatically, and changes are saved as you work.
3. Choose **Link hosts or folders** next to the page title to link a note to a host, a host folder, or the local terminal. Select **Notes** in the session toolbar to open and edit linked pages in the sidebar. If there are none, SshSail creates one. You can widen the sidebar, zoom, or scroll horizontally.

Images can be viewed on the page. Other files can be downloaded. Attachments larger than 2 MiB can be encrypted and uploaded to the enabled sync service for download. The limit is 20 MiB per attachment. Use the import and export buttons at the top of the notebook tab to move notebooks between devices.

Pasting screenshots on Linux requires `wl-clipboard` on Wayland or `xclip` on X11. The Ubuntu package recommends both.

## Your data and backups

Under **Settings → Backup and sync → Backup contents**, choose what to keep, including hosts, command sets, notes, settings, AI, MCP, login credentials, and SSH private keys. Select **Export encrypted backup** to save a local file. Restore it from the same settings page on another computer, and keep your backup password.

**Cloud backup** works with WebDAV, S3, GitHub Gist, Gitee, Gitea, GitLab, Google Drive, OneDrive, Baidu Netdisk, SSH, SFTP, and FTP. You can save several services. Open a service’s **More** menu to test the connection, enable the service, or back up to it while it is inactive.

Google Drive, OneDrive, and Baidu Netdisk have separate **Folder** and **File name** fields. Enter a name like `aaa` or a nested path like `aaa/backup`. The first backup creates any missing folders. Google Drive defaults to **My Drive/SshSail**. New OneDrive and Baidu Netdisk profiles prefill `SshSail` as a subfolder of their app folders.

For SSH, SFTP, and FTP, pick a saved host or enter its details manually. The default folder is `SshSail` inside the remote login directory. Use **Folder** to change it.

Select **Notes** under **Backup content** to include note text, local images, and local files in the encrypted backup. Large attachments uploaded directly to the cloud are stored alongside the backup. The archive stores a reference to each one. GitHub Gist and Gitee keep large attachments in separate private snippets. After restoring, downloading large attachments requires access to the original cloud service.

For Google Drive, add `https://www.googleapis.com/auth/drive.file` in Google Cloud under **Data Access**, then authorize in the browser from SshSail and save. After syncing, you can see the encrypted backup in the selected folder on the Google Drive website. This scope provides access to files and folders the app creates or has been granted access to.

An existing Google Drive profile can still access its hidden backup. To keep that access, leave the existing profile in place and add a new Google Drive profile. Enable the new profile to start syncing to a visible folder.

**Sync now** and **Restore from cloud** use the enabled service. Automatic sync runs when the workspace is unlocked and idle, then checks again every 5 minutes. If a sync fails, look next to **Sync actions** for the reason. To replace the entire cloud backup with this device’s data, select **Overwrite cloud backup** and confirm. The replacement contains only the items you selected on this device.
