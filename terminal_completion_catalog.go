package main

import "strings"

type completionGroup struct{ command, entries string }

// Common command forms are maintained here as literal text. Shell Tab
// completion still handles installation-specific arguments and file names.
var commonCommands = []completionGroup{
	{"apt", "list|list --installed|show|policy|full-upgrade|reinstall|autoremove|clean|download|edit-sources"},
	{"dpkg", "-i|-l|-L|-S|--status|--configure -a"},
	{"dnf", "check-update|upgrade|install|remove|search|info|list installed|clean all"},
	{"pacman", "-S|-Syu|-Ss|-Q|-Qi|-Rns"},
	{"snap", "list|find|info|install|refresh|remove"},
	{"flatpak", "list|search|info|install|update|uninstall|run|remotes"},
	{"brew", "list|search|info|upgrade|uninstall|doctor|cleanup|services list|services start|services stop"},
	{"git", "clone|fetch|push|branch|branch -a|branch -d|switch -c|restore|restore --staged|checkout|merge|rebase|rebase --continue|rebase --abort|stash|stash list|stash pop|remote -v|remote add|tag|show|diff --staged|status --short|log --graph|log --oneline --graph|commit -m|reset --soft|rev-parse|reflog|worktree list"},
	{"docker", "pull|push|build|build -t|run|run --rm|run -it|ps -a|images|image ls|image inspect|image rm|inspect|exec|exec -it|logs -f|logs --tail|start|stop|restart|rm|rmi|stats|top|network ls|network inspect|volume ls|volume inspect|system df"},
	{"docker compose", "up|build|pull|ps|logs|logs -f|logs --tail|exec|run|start|stop|restart|config|top|images"},
	{"podman", "ps|ps -a|pull|build|run|run --rm|exec -it|inspect|logs|stop|images"},
	{"systemctl", "start|stop|restart|reload|enable|disable|enable --now|disable --now|is-active|is-enabled|daemon-reload|list-units|list-unit-files|--failed|--user"},
	{"journalctl", "-u|-f|-b|-k|-n|--since|--list-boots|--disk-usage|--no-pager"},
	{"service", "--status-all"},
	{"loginctl", "list-sessions|session-status|show-session"},
	{"crontab", "-l|-e"},
	{"kubectl", "get|get pods -A|get nodes|get services|get deployments|get namespaces|describe|logs|logs -f|exec|exec -it|apply -f|delete -f|port-forward|rollout status|rollout restart|config current-context|config get-contexts|config use-context|config view|cluster-info|top pods|top nodes"},
	{"helm", "list|search repo|repo list|repo add|repo update|show values|template|install|upgrade|uninstall|status"},
	{"terraform", "init|fmt|validate|plan|apply|output|show|state list|workspace list"},
	{"ansible", "--version|--list-hosts|-i|-m"},
	{"ip", "addr show|link show|route show|route get|neigh show"},
	{"ss", "-lntp|-lntu|-tnp|-s"},
	{"nmcli", "device status|connection show|device wifi list"},
	{"ufw", "status|status verbose|allow|deny|delete|show added"},
	{"curl", "-I|-i|-L|-sS|-v|--fail|--connect-timeout|-o|-O|-X|-H|-d"},
	{"wget", "-c|-O|--spider|--quiet|--timeout=|--tries="},
	{"ping", "-c|-i|-W"},
	{"dig", "+short|+trace"},
	{"openssl", "version|s_client|s_client -connect|x509 -noout -text|rand -hex|dgst -sha256"},
	{"ssh", "-p|-i|-J|-L|-R|-D|-v|-N|-o"},
	{"ssh-keygen", "-t ed25519|-t rsa|-l -f|-F|-R"},
	{"ssh-copy-id", "-i|-p"},
	{"ssh-add", "-l|-L|-D"},
	{"scp", "-r|-P|-i|-J"},
	{"sftp", "-P|-i|-b"},
	{"rsync", "-av|-avh|-aH|--dry-run|--progress|--exclude"},
	{"ls", "-l|-a|-la|-lh|-lah|-lt|-ltr"},
	{"mkdir", "-p|-v"},
	{"cp", "-a|-r|-i|-v"},
	{"mv", "-i|-n|-v"},
	{"rm", "-i|-r|-v"},
	{"touch", "-a|-m"},
	{"ln", "-s|-sv"},
	{"chmod", "+x|-R|644|755"},
	{"chown", "-R"},
	{"find", ".|-name|-iname|-type f|-type d|-maxdepth|-mtime"},
	{"grep", "-n|-r|-i|-v|-E|-F|-l|-A|-B|-C"},
	{"rg", "-n|-i|-g|-l|-C|--files|--hidden"},
	{"sed", "-n|-E|-i"},
	{"awk", "-F"},
	{"sort", "-n|-r|-u|-h"},
	{"uniq", "-c|-d"},
	{"wc", "-l|-w|-c"},
	{"head", "-n"},
	{"tail", "-f|-F|-n"},
	{"du", "-h|-sh|-h --max-depth=1"},
	{"df", "-h|-T|-i"},
	{"free", "-h|-m"},
	{"lsblk", "-f|-o"},
	{"ps", "aux|-ef|-eo"},
	{"top", "-b|-p"},
	{"lsof", "-i|-p|-nP"},
	{"date", "-u|-Is"},
	{"uname", "-a|-r|-m"},
	{"tar", "-czf|-xzf|-tzf|-cf|-xf|-tf|-C"},
	{"gzip", "-k|-d|-l"},
	{"zip", "-r|-q"},
	{"unzip", "-l|-t|-d"},
	{"go", "version|env|fmt|mod tidy|mod download|mod verify|mod vendor|build ./...|test -v|test -race|test ./...|run|vet ./...|list ./...|generate ./..."},
	{"npm", "ci|init|run|run start|run test|test|start|exec|update|uninstall|outdated|audit|list"},
	{"pnpm", "install|add|remove|run dev|run build|test|exec|dlx"},
	{"yarn", "install|add|remove|dev|build|test"},
	{"python3", "-V|-m venv|-m pip|-m http.server|-m pytest"},
	{"pip", "install|uninstall|list|show|freeze|check|install -r"},
	{"uv", "run|sync|lock|venv|pip install|python install"},
	{"cargo", "build|build --release|check|test|run|fmt|clippy|update"},
	{"make", "-j|-n|-C"},
	{"cmake", "-S . -B build|--build build|--install build"},
	{"dotnet", "build|run|test|restore|publish|new|--info"},
	{"gh", "auth status|repo clone|repo view|pr list|pr view|pr checkout|pr create|issue list|release list|release view"},
	{"tmux", "new -s|ls|attach -t"},
	{"screen", "-S|-ls|-r"},
	{"Get-ChildItem", "-Path|-Recurse|-Force|-Filter"},
	{"Get-Content", "-Path|-Tail|-Wait|-Raw"},
	{"Get-Process", "-Name|-Id"},
	{"Get-Service", "-Name"},
	{"Set-Location", "-Path"},
	{"Copy-Item", "-Path|-Destination|-Recurse"},
	{"Remove-Item", "-Path|-Recurse|-WhatIf"},
	{"Test-Path", "-Path"},
	{"Select-String", "-Path|-Pattern|-CaseSensitive"},
	{"Get-Command", "-Name"},
	{"winget", "list|show|upgrade|uninstall|source list|source update"},
	{"ipconfig", "/all|/flushdns"},
	{"where", "/R"},
}

var commonFlags = []completionGroup{
	{"apt", "-y --assume-yes --no-install-recommends --download-only --simulate --quiet"},
	{"git", "--version --help --no-pager -C"},
	{"git add", "-A --all -u --update -p --patch --dry-run"},
	{"git blame", "-L -w --show-name"},
	{"git branch", "-a --all -r --remotes -d --delete -m --move --show-current"},
	{"git clone", "--depth --branch --single-branch --recurse-submodules --filter -b"},
	{"git commit", "-m --message -a --all --amend --no-edit --signoff"},
	{"git diff", "--staged --cached --stat --name-only --name-status --check --color -w"},
	{"git fetch", "--all --prune --tags --depth"},
	{"git log", "--oneline --graph --all --decorate --stat --since --until --author --pretty -n"},
	{"git pull", "--rebase --no-rebase --ff-only --no-commit"},
	{"git push", "-u --set-upstream --tags --dry-run --force-with-lease"},
	{"git status", "-s --short -b --branch --porcelain --untracked-files"},
	{"docker build", "-t --tag -f --file --build-arg --no-cache --pull --platform --target --progress"},
	{"docker compose", "-p --project-name -f --file --profile --env-file"},
	{"docker compose up", "-d --detach --build --no-build --force-recreate --no-deps"},
	{"docker exec", "-i -t -it -u --user -w --workdir -e --env"},
	{"docker logs", "-f --follow --tail --since --until -t --timestamps"},
	{"docker run", "-d --detach -i -t -it --rm --name -p --publish -v --volume --mount -e --env --env-file --network --restart -w --workdir -u --user --platform"},
	{"kubectl", "-n --namespace -A --all-namespaces --context --kubeconfig -o --output -l --selector --watch --dry-run"},
	{"kubectl logs", "-f --follow --tail --since --previous --timestamps -c --container"},
	{"kubectl get", "-A --all-namespaces -n --namespace -o --output -l --selector -w --watch --show-labels --no-headers"},
	{"systemctl", "--user --system --no-pager --no-legend --all --type --state"},
	{"journalctl", "-u --unit -f --follow -n --lines -b --boot -k --dmesg --since --until --no-pager -p --priority -o --output"},
	{"ssh", "-p -i -J -L -R -D -o -F -N -T -t -v -4 -6 -A"},
	{"scp", "-r -p -P -i -J -C -v -4 -6"},
	{"rsync", "-a -v -r -h -z -n --dry-run --progress --partial --exclude --exclude-from --include -e"},
	{"curl", "-I --head -i --include -L --location -s --silent -S --show-error -v --verbose -f --fail -o --output -O --remote-name -X --request -H --header -d --data --data-raw --json --connect-timeout --max-time --retry"},
	{"ls", "-l -a -A -h -t -r -R -d -S --color --group-directories-first"},
	{"grep", "-r -R -n -i -v -E -F -l -c -w -A -B -C --include --exclude --color"},
	{"find", "-name -iname -type -maxdepth -mindepth -mtime -mmin -size -print -print0 -exec"},
	{"go test", "-v -race -run -count -bench -benchmem -cover -coverprofile -timeout"},
	{"go build", "-o -tags -ldflags -trimpath"},
	{"winget", "--id --name --source --exact --version --silent --accept-source-agreements"},
}

func addCommonCompletions(lookup string, add func(string, string) bool) {
	for _, group := range commonCommands {
		start := group.command + " "
		if strings.HasPrefix(group.command, lookup) {
			if !add(group.command, "") {
				return
			}
		} else if !strings.HasPrefix(lookup, start) {
			continue
		}
		for entry := range strings.SplitSeq(group.entries, "|") {
			if len(lookup) > len(start) && !strings.HasPrefix(entry, lookup[len(start):]) {
				continue
			}
			if !add(start+entry, "") {
				return
			}
		}
	}
	lastSpace := strings.LastIndexByte(lookup, ' ')
	if lastSpace < 0 || !strings.HasPrefix(lookup[lastSpace+1:], "-") {
		return
	}
	leader, fragment := strings.TrimSpace(lookup[:lastSpace]), lookup[lastSpace+1:]
	if strings.ContainsAny(leader, "\"'\\|;&") {
		return
	}
	var flags completionGroup
	for _, group := range commonFlags {
		if (leader == group.command || strings.HasPrefix(leader, group.command+" ")) && len(group.command) > len(flags.command) {
			flags = group
		}
	}
	words := " " + leader + " "
	for flag := range strings.FieldsSeq(flags.entries) {
		if strings.HasPrefix(flag, fragment) && !strings.Contains(words, " "+flag+" ") && !add(lookup[:lastSpace+1]+flag, "") {
			return
		}
	}
}
