package app

import (
	"context"
	"embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

//go:embed zskills/*/SKILL.md
var zSkillFiles embed.FS

type zSkill struct {
	name, source, root, file, body string
	plugin                         bool
}

func zBuiltin(name, title string) zSkill {
	b, _ := zSkillFiles.ReadFile("zskills/" + name + "/SKILL.md")
	_, body, ok := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n---\n")
	if !ok {
		panic("missing embedded ZCode skill: " + name)
	}
	return zSkill{name: name, source: title, body: strings.TrimSpace(body)}
}

var (
	zTokenSkill    = zBuiltin("zcode-token-saver", "节省 Token")
	zCacheSkill    = zBuiltin("zcode-cache", "提高缓存命中率")
	zDispatchSkill = zBuiltin("zcode-dispatch", "任务分派")
	zSummarySkill  = zBuiltin("zcode-summary", "结果汇总")
	zRecoverSkill  = zBuiltin("zcode-resume", "恢复任务")
	zBuiltinSkills = []zSkill{zTokenSkill, zCacheSkill, zDispatchSkill, zSummarySkill, zRecoverSkill}
)

func zSkillChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.", r)
}

// Discover names only. Never load plugin code, run installers or scan a
// project's entire tree. A plugin's presence on disk does not mean it is enabled.
func zDiscoverSkills(ctx context.Context, project, home, data string) []zSkill {
	var entries []zSkill
	seen := map[string]bool{}
	for _, s := range zBuiltinSkills {
		seen[s.name] = true
	}
	add := func(s zSkill) {
		if s.name == "" || len(s.name) > 128 || strings.IndexFunc(s.name, func(r rune) bool { return !zSkillChar(r) }) >= 0 {
			return
		}
		key := s.name
		if s.plugin {
			key = s.source + "/" + s.name
		}
		if !seen[key] {
			seen[key] = true
			entries = append(entries, s)
		}
	}
	scan := func(base, source string, dirs ...string) {
		if !filepath.IsAbs(base) || ctx.Err() != nil {
			return
		}
		root, err := os.OpenRoot(base)
		if err != nil {
			return
		}
		defer root.Close()
		budget := 512
		var visit func(string, int, bool)
		visit = func(dir string, depth int, plugins bool) {
			if depth > 6 || budget <= 0 || ctx.Err() != nil {
				return
			}
			info, err := root.Lstat(dir)
			if err != nil || !info.IsDir() {
				return
			}
			f, err := root.Open(dir)
			if err != nil {
				return
			}
			files, _ := f.ReadDir(512)
			f.Close()
			budget--
			slices.SortFunc(files, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
			for _, e := range files {
				if e.Name() == "SKILL.md" && e.Type().IsRegular() && depth > 0 && !plugins {
					add(zSkill{name: filepath.Base(dir), source: source, root: base, file: filepath.Join(dir, e.Name())})
					return
				}
			}
			for _, e := range files {
				if budget <= 0 || ctx.Err() != nil {
					return
				}
				name := e.Name()
				path := filepath.Join(dir, name)
				if plugins && (name == "plugin.json" || name == ".claude-plugin" || name == ".codex-plugin" || name == ".antigravity-plugin" || name == ".gemini-plugin") {
					label := filepath.Base(dir)
					if strings.Contains(filepath.ToSlash(dir), "/cache/") && depth >= 3 {
						label = filepath.Base(filepath.Dir(dir))
					}
					add(zSkill{name: label, source: source, root: base, file: dir, plugin: true})
				}
				if e.IsDir() && name != "node_modules" && name != "vendor" && (!strings.HasPrefix(name, ".") || name == ".system") {
					visit(path, depth+1, plugins && name != "skills")
				} else if plugins && e.Type().IsRegular() && (strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".ts")) && depth == 0 {
					add(zSkill{name: name, source: source, root: base, file: path, plugin: true})
				}
			}
		}
		for _, dir := range dirs {
			visit(filepath.FromSlash(dir), 0, !strings.HasSuffix(dir, "skills"))
		}
	}
	scan(data, "共享技能", "skills")
	for _, base := range []string{project, home} {
		scope := func(cli string) string {
			if base == project {
				return "项目 · " + cli
			}
			return cli
		}
		scan(base, scope("Agent Skills"), ".agents/skills", ".agents/plugins")
		scan(base, scope("Codex"), ".codex/skills", ".codex/plugins/cache")
		scan(base, scope("Claude Code"), ".claude/skills", ".claude/plugins/cache")
		scan(base, scope("DeepSeek Harness"), ".dsh/skills", ".dsh/plugins")
		scan(base, scope("OpenCode"), ".opencode/skills", ".opencode/plugins", ".config/opencode/skills", ".config/opencode/plugins")
		scan(base, scope("Antigravity CLI"), ".agent/skills", ".gemini/config/skills", ".gemini/antigravity/skills", ".gemini/config/plugins")
		scan(base, scope("Pi"), ".pi/skills", ".pi/agent/skills", ".pi/extensions", ".pi/agent/extensions")
		scan(base, scope("Qoder CLI"), ".qoder/skills", ".qoder/plugins")
	}
	return entries
}

const zSkillBudget = 32 << 10

var errZSkill = errors.New("技能不可用，请检查 SKILL.md 是否为有效文本且不超过 32 KiB")

// Only a deliberate selection can include local instructions. The root
// constrains both the scan and this second open after the menu was shown.
func (s zSkill) load() (zSkill, error) {
	if s.plugin {
		return s, errZSkill
	}
	if s.body != "" {
		return s, nil
	}
	r, err := os.OpenRoot(s.root)
	if err != nil {
		return s, errZSkill
	}
	defer r.Close()
	info, err := r.Lstat(s.file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > zSkillBudget {
		return s, errZSkill
	}
	f, err := r.Open(s.file)
	if err != nil {
		return s, errZSkill
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, zSkillBudget+1))
	if err != nil || len(b) > zSkillBudget || !utf8.Valid(b) || slices.Contains(b, byte(0)) {
		return s, errZSkill
	}
	body := strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
	if strings.HasPrefix(body, "---\n") {
		if _, after, ok := strings.Cut(body, "\n---\n"); ok {
			body = strings.TrimSpace(after)
		}
	}
	if body == "" {
		return s, errZSkill
	}
	s.body = body
	return s, nil
}

func zSkillPrompt(skills []zSkill, text string) (display, body string) {
	var names []string
	for _, s := range skills {
		names = append(names, "$"+s.name)
		body += "\nSelected skill " + s.name + " (within existing permissions):\n" + s.body + "\n"
	}
	return strings.TrimSpace(strings.Join(names, " ") + " " + text), body
}

func writeSkillText(b *strings.Builder, text string) {
	if text == "" {
		return
	}
	for _, s := range zBuiltinSkills {
		if strings.Contains(b.String(), s.body) {
			_, section := zSkillPrompt([]zSkill{s}, "")
			text = strings.ReplaceAll(text, section, "")
		}
	}
	b.WriteString(text)
}
