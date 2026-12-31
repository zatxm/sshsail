# SshSail

[简体中文](README.md) · **English**

SshSail is a lightweight SSH client for **desktops** (Linux, Windows, and macOS) and **phones**. Organize hosts on your computer, restore an encrypted backup on your phone, then connect to servers, check their load, or transfer files on the go.

Both the desktop and phone apps include an **AI assistant**. On desktop, **[ZCode](#zcode)** lets multiple AI coding agents work together on the same project.

[Download SshSail](https://github.com/zatxm/sshsail/releases/latest) · [Desktop installation](#desktop) · [First desktop connection](#connect-for-the-first-time) · [Phone installation](#phones) · [LINUX DO community](https://linux.do)

## ZCode

**Give several coding agents a task and follow their progress in one chat.** You choose the lead and which other agents it can call. The lead can work alone, split the task, follow up with individual agents, and bring their findings back to the conversation.

For example, open a project with uncommitted changes, make **Codex** the lead, select **Claude Code** and **OpenCode**, and try this review.

> Review my uncommitted changes. Ask Claude Code to look for regressions and OpenCode to find gaps in test coverage. Cross-check their findings and list the issues by severity, with file names and line numbers. Leave the files unchanged for now.

### Start your first task

1. **Install and sign in.** Install one or more supported command-line tools (CLIs) on your computer and sign in from a terminal. ZCode supports **Codex, Claude Code, DeepSeek Harness (dsh), OpenCode, Antigravity CLI, Pi, and Qoder CLI**. You can use ZCode without adding an AI provider in SshSail.
2. **Enable ZCode.** Open **Settings → AI**, enable **ZCode**, and click the gear to open ZCode settings. Click the pencil next to an assistant, then the magnifying glass to **Auto-detect** its program. You can also enter a path or use the folder button to select a program. Check the path and click **Save**. Each CLI has its own model, reasoning effort, permissions, and proxy settings.
3. **Choose an agent.** Open AI chat, switch to **ZCode**, and pick one assistant under **Select CLIs** to start asking questions. With no project selected, files stay in `zcode/` inside your SshSail user data folder. To work on an existing project or use multiple agents, select the project folder, pick a lead, and check the other agents you want it to use. Changes made with the gear in this picker apply only to the current chat.

### Follow the work

- **Check progress.** Expand a subtask or command to see assignments, output, and elapsed time. You can stop an individual queued or running subtask.
- **Add instructions.** While the task is running, type a follow-up such as “Focus on sign-in and file uploads” and click **Add task**. The lead picks it up on its next turn.
- **Switch assistants.** Changing the lead or team in the same project keeps the conversation together. The new lead receives relevant chat history. When you switch back, a lead that can resume its own session receives only the exchanges it missed. Choose **New chat** to start a separate conversation.
- **Resume after an interruption.** Send “continue” in the original project chat. With **Save conversation** enabled, reopen the task under **Chat history → ZCode** after restarting SshSail.
- **Choose skills.** Type `$` or click **$** in the composer to search for skills and see local plugins. Remove a selected skill by clicking its × before sending. Each CLI decides which plugins are active.

### Skills and caching

ZCode uses five built-in skills for project work as needed. They help agents conserve tokens, reuse cached context, delegate tasks, summarize results and resume interrupted work. Open **ZCode settings → Shared skills**, create a folder for each skill and add a `SKILL.md` file. You can select it with any CLI. Only select trusted skills because their instructions go to the agents working on your task.

Enable **Save conversation** and send follow-ups in the same project and chat. Changing a worker’s model or reasoning effort preserves the lead session. As the context fills up, ZCode keeps the original goal, recent messages and task outcomes in a compact local summary. The conversation stays available.

ZCode flags drops of at least 10 percentage points in the lead’s cache hit rate. The countdown uses the cache lifetime reported by the lead. If unavailable, set **Estimated cache lifetime (minutes)** in ZCode settings or leave it blank to hide the timer. The timer sends no requests.

CLIs run on your computer and may contact online models, read or write files, and run commands. Start with **Ask** permissions and use only projects you trust.

<details>
<summary>Parallel work, project files, and permissions</summary>

When you select the root of a Git repository with at least one commit, ZCode runs up to four subtasks in parallel by default. Each gets a separate Git worktree that includes your uncommitted changes. ZCode integrates changes in assignment order. Clean Git merges need no confirmation. In other folders, including repository subdirectories, or when Git is unavailable, subtasks run one at a time.

**ZCode settings → Auto-merge** is off by default. For text conflicts, chat lists the affected files. Choose **Auto-merge** for this conflict only, or **Merge manually** to open the temporary worktree, edit and save the files, then click **Finish merge**. Enabling the setting lets the lead handle conflicts without prompting for a merge choice. CLI tool permissions and task token limits still apply.

The lead gets up to two attempts. If checks fail, the files change again during review, or you choose **Later**, ZCode keeps the current project files. Find the local patch directory under **Subtasks → Recovery patches**. Treat patches as private because they may contain uncommitted source code.

**Review and undo** require Git on your machine. After a single-agent or multi-agent turn, expand **Files edited** to see line counts and select a file to inspect its diff. **Undo this turn** previews the full reversal before confirmation. If the branch, commit or any affected file has changed since the turn ended, ZCode stops without overwriting your work.

The summary covers net changes in the selected folder, including manual edits during the turn. It excludes unmerged worker patches. Undo keeps your chat and Git staging area intact. When you save a conversation, SshSail stores its diffs locally under `zcode-changes/` in your app data directory and removes them when you delete that history.

In **ZCode settings**, you can limit parallel tasks, automatic reports, worker sessions, tokens per task, and the time each CLI call can take. Leave a field blank for no limit. Click an assistant’s gear to choose a model and reasoning effort for each role.

With **Save conversation** enabled, ZCode reuses each agent’s own session when available. It batches nearby reports and sends summaries first. The lead can request details.

Usage includes input and output reported by all agents. The cache hit rate covers only inputs with cache data. Once reported usage reaches the task limit, ZCode stops starting new calls. Active calls can finish. Some CLIs delay or omit usage reports, so actual usage may exceed the limit.

The lead’s permissions limit what other agents can do. **Always allow** covers identical actions in the same session for this task only. The lead works directly in your project folder. Stopping a task does not undo changes already written.

</details>

## Download and install

Download the package for your device from [GitHub Releases](https://github.com/zatxm/sshsail/releases/latest).

### Desktop

The Ubuntu amd64 package is about 8.6 MiB. Most Intel and AMD computers use `amd64` or `x86_64`. ARM computers use `arm64` or `aarch64`. On a Mac, check **About This Mac** and choose `arm64` for Apple silicon or `amd64` for Intel.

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

### Phones

For most phones, download the file ending in **`arm64.apk`**. For x86_64 devices or emulators, choose the file ending in `amd64.apk`. Open the APK and follow the installation prompts.

- **Connect for the first time.** Tap **＋** under **Hosts**, choose SSH or SFTP, enter the address and login details, then tap **Save and connect**. Verify the host key fingerprint on first connection.
- **Bring your hosts over from desktop.** Go to **Settings → Backup and sync → Restore backup** and select the encrypted backup you exported on your computer. To import just your host configuration, use **Hosts → More → Import**.
- **Work on the go.** Switch connections under **Sessions**. Open **More** in the upper right of an SSH session to monitor the host. Under **Tools**, you can find command sets, notes, and AI chat in App and General modes.
- **Update the app.** Open **Settings → App updates** to check for updates or enable automatic checks. When an update is available, confirm the download for your device’s architecture and follow the installation prompts.

## Connect for the first time

On desktop, connect to multiple hosts, transfer files, use remote desktops, and monitor server load in one window. Keep commands and checklists in notes linked to each host.

![Classic White with hosts grouped into folders on the left, an SSH terminal in the center, and CPU, memory, disk I/O, and network metrics on the right](docs/screenshots/terminal-classic-white.png)

The interface starts in Simplified Chinese. To switch to English, click the settings gear at the lower left, open **通用** (General) and choose **English** under **语言** (Language).

1. Launch SshSail. Linux and macOS open a local terminal. Windows opens an empty workspace. Click **＋** in the tab bar to open a local terminal at any time.
2. Open **Hosts** in the sidebar and click **＋** next to the host list. Choose a protocol and enter a name, address and port. For SSH, choose a username and an authentication method such as a password or private key.
3. Choose **Save and connect**. Next time, double-click the host to reconnect. On your first SSH connection, verify the server's host key fingerprint with its administrator.
4. To transfer files, click **SFTP** at the bottom of an SSH session. The file browser opens in the control panel. Double-click a folder to open it, upload from the toolbar, or right-click a file to download it. For file-only access, create an FTP or SFTP host and double-click it to open its directory.

You can also connect over Telnet, serial, Mosh, VNC, RDP, or ADB. Import or generate SSH private keys in **Keys**, and open **Known hosts** from the **Hosts** header. To reuse a login across several hosts, add a shared credential under **Settings → Security**.

To connect a device over ADB, install SDK Platform-Tools. In an **ADB** host, detect an authorized device or enter its serial number or wireless debugging address and port. Install scrcpy to open screen mirroring when connecting.

## Everyday tasks

| To | How |
| --- | --- |
| Organize tabs | Drag tabs to reorder them, double-click a local terminal tab to rename it, or right-click a tab to close several at once. Closing the last tab leaves the window open |
| Reuse commands | Save frequently used commands in folders under **Command sets** and send them from the session toolbar. Turn off immediate execution to edit a command before pressing Enter |
| Complete commands | Turn on **Command completion** under **Settings → Terminal**. It is off by default. Use `↑` and `↓` to choose a suggestion and Enter to insert it. Press `Ctrl+Shift+Space` to toggle completion |
| Record or replay a terminal | Start or stop recording from the session toolbar and replay it under **Settings → View recordings**. Recordings include terminal input and output, including passwords that were hidden as you typed them |
| Adjust the interface | Change the language and theme under **Settings → General**. Under **Terminal**, choose an original or classic palette and adjust the font, spacing, and cursor. To change key bindings, open **Keyboard shortcuts** |
| Chat with AI | Add a provider under **Settings → AI**. In the default **App** mode, combine steps in one request, such as “Switch to dark mode, set terminal line spacing to 1.3, then open the toolbox.” You can also connect to a host by part of its name, organize host folders and snippets, or read and append to notes. Choose a host if several match. With **Full access**, AI can restart SshSail immediately, closing active sessions. Switch to **General** to talk directly to the model. Use @ to reference notes or snippets and adjust permissions and reasoning effort in chat. |
| Ask for several readings | In **App** mode, ask “Check uptime and free disk space on this terminal.” If the model requests multiple readings at once, SshSail checks permissions for each in order. Each counts toward the tool call limit. A batch can contain up to 8 queries. Canceling stops the remaining queries. Changes run one step at a time. |
| Check before sending | Choose **＋ → Preview before sending** to inspect your question, referenced text, prior messages and image names. When masking is enabled, prior text is checked again before sending. Review images yourself. In App mode, subsequent tool results follow your permission settings. |
| Change models | Changing models within a provider keeps the conversation context. Switching providers starts with just the new question and its attachments. Select **Include history and images** before sending to share the previous context. Otherwise the older messages remain visible locally and follow-up questions start from the new message. |
| Resume an interrupted chat | In General mode, click **Continue** below a partial reply. If no text arrived, you can switch models and click **Edit again** to review the original question and attachments before sending. These actions are disabled while you have another draft. |
| Review AI actions | Expand **Activity** below an App reply to see the last 30 steps. “Started” means a local form opened or a task began. Check the relevant window for the result. Tightening permissions or enabling sensitive data masking stops subsequent steps. |
| Set up a proxy | Enter a proxy address such as `socks5://127.0.0.1:1081` in **Settings → General** and press Enter or click Save. Hosts, app updates, AI providers and each ZCode CLI have separate proxy switches, all off by default. |
| Work with ZCode | Switch to [ZCode](#zcode) in AI chat and choose a local project and coding agents. Each mode has its own chat history. |
| Use Antigravity CLI | [Install Antigravity CLI](https://antigravity.google/docs/install/), then choose **Antigravity CLI** under **Settings → AI → Add provider**. Enter the full path to `agy` if needed. Save, open the model list, check your sign-in, and sign in if needed. Fetch models or keep `default` to use the CLI default. Text chat only. |
| Check host load with AI | In **App** mode, select a local terminal or built-in SSH session on Linux, Windows, or macOS. Ask “How busy are the CPU and disk?” or “Which processes use the most memory?” SshSail samples on demand. Process reports include names, PIDs, and usage without command arguments. |
| Connect and continue with AI | Ask “Connect to Lab and check memory usage” or “Connect to SG and open the file panel.” With built-in SSH, chat links to the new terminal after the shell opens. If the connection fails or you cancel host selection, follow-up steps stop. Asking only to connect leaves the chat linked to its previous terminal. You can also ask which sessions are still connecting. |
| Manage hosts with AI | In App mode, ask “Save an SSH host named Lab at server.example with a 30-second keepalive.” This saves the profile without connecting. Enter passwords and private keys in the local form. When disconnected, you can ask AI to rename the host or change its keepalive, encoding, or transfer settings. |
| Organize hosts in bulk with AI | Try “List SSH hosts with web in their names in the Dev folder” or “Move all SSH hosts from Dev to Ops.” Review the list before confirming. Batch moves exclude subfolders. Deleting a folder removes its subfolders, moves their hosts to the parent, and keeps your notes. |
| Organize notes with AI | Ask “Create a Checks section in the Ops notebook, move Daily check there and link it to the Lab host.” You can also create notebooks, rename pages, remove direct links or ask “Which notes for Lab have Nginx in the title?” Listings omit note contents. Specify the source section when titles match more than one page. |
| Manage sessions with AI | Ask “Switch to the Lab session” or “Rename the current tab to Logs.” Switching tabs keeps chat linked to the original terminal. Try “Link this chat to the open Lab terminal and check memory usage.” If a request needs a terminal and none is linked, choose one in chat to continue. Unlinking leaves the session open. Closing a session requires confirmation. |
| Back up and sync with AI | Ask “Did my last sync succeed?” or “What is included in my backups?” Try “Test the sync service, then sync if it succeeds” or “Export an encrypted backup.” A failed test stops the workflow. Chat reports completion or conflicts. Cloud actions use the active service. Enter passwords locally and confirm before replacing a cloud backup or restoring data. |
| Manage recordings with AI | In the linked terminal, ask “Start recording” and choose where to save it. Recordings include terminal output and keystrokes. Try “How long have I been recording?” or “Stop recording, then open the playback picker after saving.” If saving fails, chat tells you whether a recovery copy was saved locally. Status reports contain only recording state, duration and bytes. |
| Browse remote folders with AI | Link an SSH terminal and ask “Open logs and list the five most recently modified files,” “Go up one folder and refresh,” or “Create docs, enter it and upload a file.” You can also ask for the file panel path or the three largest .log files. Queries use visible entries only. Navigation leaves the shell working directory unchanged. |
| Manage remote files with AI | With an SSH terminal linked, ask “List log files in the file panel,” “Download app.log,” or “Rename notes.txt to readme.txt.” Try “Create folders docs and logs, then list the current directory.” Chat waits for each remote change to finish and stops on failure. Actions stay in the current directory. Review the host and path before deleting an item. Choose download locations and transfer retry options locally. |
| Manage transfers with AI | Link an SSH terminal and ask “Open the file panel,” “Check transfer progress,” or “Upload a folder.” Choose a local file or folder to upload to the current directory. Chat shows progress and the final result for uploads, downloads and retries. If a file already exists, you choose whether to skip, resume or replace it. |
| Organize snippets with AI | In App mode, try “Find scripts with check in their name in the Ops folder” or “Rename the Ops snippet folder to Maintenance.” Searches return only names, types and folders. Deleting a snippet or an empty folder requires local confirmation. |
| Run a saved snippet with AI | Select the active terminal in chat and ask “Run the Daily check snippet.” Review the command and destination before sending or running it. Ask “Run the Daily check script in batch” to choose hosts. Specify the folder if multiple snippets share a name. Chat confirms delivery for commands and reports the result or batch totals when scripts finish. Ask “Did the last script succeed?” or “Open the script panel.” Script output and interactive input stay local. |
| Connect an external tool | In **Settings → AI → MCP**, choose what to share, set permissions, and copy the settings for your tool under **Client configuration** |
| Use the toolbox | Open **Toolbox** in the lower-left sidebar to use the basic and scientific calculator, convert timestamps, generate passwords, format JSON or XML, test regular expressions, and read QR codes. You can copy the results |

Use `Ctrl+Tab` and `Ctrl+Shift+Tab` to move between tabs, or `Ctrl+1` through `Ctrl+9` to jump to a tab. To select text across several screens, drag to the top or bottom of the terminal and keep holding. `Ctrl+Shift+A` selects all retained terminal text.

## Use notebooks

![A Classic White notebook page with health check commands, a checklist, a deployment table, and handover notes](docs/screenshots/notebook-classic-white.png)

1. Choose **Notes** in the sidebar, then **Open notebooks** to edit in the **Notebooks** tab. Organize your notes into notebooks, sections, and pages. Use the search box in the control panel to find notes by title or contents.
2. Click an empty spot on the page to start typing. While editing, use the toolbar to insert code blocks, tasks, images, or files at the caret. Press `Ctrl+V` (`⌘V` on Mac) to paste text or a screenshot. Use the handle at the top of a block to move it, or drag the right edge to resize it. Text wraps automatically, and changes are saved as you work.
3. Choose **Link hosts or folders** next to the page title to link a note to a host, a host folder, or the local terminal. Select **Notes** in the session toolbar to open and edit linked pages in the sidebar. If there are none, SshSail creates one. You can widen the sidebar, zoom, or scroll horizontally.

On a phone, choose **Tools → Notes** or open **More → Notes** in a session to see linked pages. To sync pages, select the same service and enable **Notes** in **Backup and sync** on both devices. You can also import or export `.ssnotes` files from **More** in the notes list. These files are unencrypted, so keep them in a safe place.

Images can be viewed on the page. Other files can be downloaded. Attachments larger than 2 MiB can be encrypted and uploaded to the enabled sync service for download. The limit is 20 MiB per attachment. Use the import and export buttons at the top of the notebook tab to move notebooks between devices.

Pasting screenshots on Linux requires `wl-clipboard` on Wayland or `xclip` on X11. The Ubuntu package recommends both.

## Your data and backups

Under **Settings → Backup and sync → Backup contents**, choose what to keep, including hosts, command sets, notes, settings, AI, MCP, login credentials, and SSH private keys. Select **Export encrypted backup** to save a local file. Restore it from the same settings page on another computer, and keep your backup password.

Select **Settings** to sync the shared proxy address, the app update switch and connection modes for matching backup destinations. Host and AI proxy switches travel with their respective entries. **ZCode** is opt-in and includes project and CLI paths, models, permissions and proxy preferences. Check paths and permissions after switching devices. CLI logins, chats and project files stay on the original device.

Sync services use **Direct** by default. **Proxy** uses the address in General. **Direct first** tries a direct connection and falls back to the configured proxy if the connection fails.

**Cloud backup** works with WebDAV, S3, GitHub Gist, Gitee, Gitea, GitLab, Google Drive, OneDrive, Baidu Netdisk, SSH, SFTP, and FTP. You can save several services. Open a service’s **More** menu to test the connection, enable the service, or back up to it while it is inactive.

Google Drive, OneDrive, and Baidu Netdisk have separate **Folder** and **File name** fields. Enter a name like `aaa` or a nested path like `aaa/backup`. The first backup creates any missing folders. Google Drive defaults to **My Drive/SshSail**. New OneDrive and Baidu Netdisk profiles prefill `SshSail` as a subfolder of their app folders.

For SSH, SFTP, and FTP, pick a saved host or enter its details manually. The default folder is `SshSail` inside the remote login directory. Use **Folder** to change it.

Select **Notes** under **Backup content** to include note text, local images, and local files in the encrypted backup. Large attachments uploaded directly to the cloud are stored alongside the backup. The archive stores a reference to each one. GitHub Gist and Gitee keep large attachments in separate private snippets. After restoring, downloading large attachments requires access to the original cloud service.

For Google Drive, add `https://www.googleapis.com/auth/drive.file` in Google Cloud under **Data Access**, then authorize in the browser from SshSail and save. After syncing, you can see the encrypted backup in the selected folder on the Google Drive website. This scope provides access to files and folders the app creates or has been granted access to.

An existing Google Drive profile can still access its hidden backup. To keep that access, leave the existing profile in place and add a new Google Drive profile. Enable the new profile to start syncing to a visible folder.

**Sync now** and **Restore from cloud** use the enabled service. Automatic sync runs when the workspace is unlocked and idle, then checks again every 5 minutes. If a sync fails, look next to **Sync actions** for the reason. To replace the entire cloud backup with this device’s data, select **Overwrite cloud backup** and confirm. The replacement contains only the items you selected on this device.

## Change the theme

Choose from six light and six dark themes in **Settings → General → Theme**. Here’s the same sample workspace shown at the top of this page, now in **Dream Blue**.

![The same host folders, SSH terminal, and monitoring panel in Dream Blue](docs/screenshots/terminal-dream-blue.png)
