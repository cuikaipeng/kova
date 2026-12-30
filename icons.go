package main

import (
	"embed"

	"github.com/egoist/mygo/ui"
	"kero/internal/proto"
)

// The icons are Framework7's, drawn after SF Symbols so that they feel at
// home on macOS, a few of other sets where it has none, and programs'
// logos from Simple Icons, as Iconify serves them: see icons/README.md.
//
//go:embed icons/*.svg
var iconFiles embed.FS

// glyph returns an icon of the set, as "f7-gear-alt".
func glyph(name string) *ui.SVG {
	b, err := iconFiles.ReadFile("icons/" + name + ".svg")
	if err != nil {
		panic("kova: no icon " + name)
	}
	return ui.MustParseSVG(b)
}

// icon draws an icon of kero's own, on 16, as a status glyph.
func icon(shapes string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` + shapes + `</svg>`))
}

var (
	sidebarIcon      = glyph("f7-sidebar-left")
	sidebarRightIcon = glyph("f7-sidebar-right")
	fileIcon         = glyph("f7-doc")
	newFileIcon      = glyph("f7-doc-badge-plus")
	newFolderIcon    = glyph("f7-folder-badge-plus")
	plusIcon         = glyph("f7-plus")
	chevronIcon      = glyph("f7-chevron-right")
	chevronUpIcon    = glyph("f7-chevron-up")
	chevronDownIcon  = glyph("f7-chevron-down")
	folderIcon       = glyph("f7-folder")
	searchIcon       = glyph("f7-search")
	terminalIcon     = glyph("meteor-terminal")
	returnIcon       = glyph("f7-return")
	gearIcon         = glyph("f7-gear-alt")
	splitRightIcon   = glyph("f7-square-split-2x1")
	splitDownIcon    = glyph("f7-square-split-1x2")
	zoomIcon         = glyph("f7-arrow-up-left-arrow-down-right")
	unzoomIcon       = glyph("f7-arrow-down-right-arrow-up-left")
	closeIcon        = glyph("f7-xmark")
	swapIcon         = glyph("f7-arrow-right-arrow-left")
	branchIcon       = glyph("f7-arrow-branch")
	diffIcon         = glyph("octicon-file-diff-16")
	wrapIcon         = glyph("octicon-wrap-16")
	unwrapIcon       = glyph("octicon-unwrap-16")
	treeIcon         = glyph("f7-list-bullet-indent")
	collapseIcon     = glyph("f7-rectangle-compress-vertical")
	expandIcon       = glyph("f7-rectangle-expand-vertical")
	revertIcon       = glyph("f7-arrow-uturn-left")
	openFileIcon     = glyph("f7-arrow-up-right-square")
	globeIcon        = glyph("f7-globe")
	chevronLeftIcon  = glyph("f7-chevron-left")
	reloadIcon       = glyph("f7-arrow-clockwise")
	copyIcon         = glyph("f7-doc-on-doc")
	linkIcon         = glyph("f7-arrow-up-right")
	editIcon         = glyph("f7-pencil")
	archiveIcon      = icon(`<rect x="2" y="3" width="12" height="3" rx="1"/><path d="M3 6v6.5a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1V6M6.5 9h3"/>`)
	sshIcon          = icon(`<rect x="2" y="2.5" width="12" height="4.5" rx="1.2"/><rect x="2" y="9" width="12" height="4.5" rx="1.2"/><circle cx="4.5" cy="4.75" r="0.6" fill="currentColor" stroke="none"/><circle cx="4.5" cy="11.25" r="0.6" fill="currentColor" stroke="none"/>`)
	uploadIcon       = icon(`<path d="M8 10.5V2.5M4.75 5.75L8 2.5l3.25 3.25M2.5 11.5v1.25A1.25 1.25 0 0 0 3.75 14h8.5a1.25 1.25 0 0 0 1.25-1.25V11.5"/>`)
	uploadFolderIcon = icon(`<path d="M2 4.5A1.25 1.25 0 0 1 3.25 3.25h3l1.3 1.5h5.2A1.25 1.25 0 0 1 14 6v6.25a1.25 1.25 0 0 1-1.25 1.25h-9.5A1.25 1.25 0 0 1 2 12.25V4.5Z"/><path d="M8 11.25V7M6 8.85 8 7l2 1.85"/>`)
	downloadIcon     = icon(`<path d="M8 2.5v8M4.75 7.25L8 10.5l3.25-3.25M2.5 11.5v1.25A1.25 1.25 0 0 0 3.75 14h8.5a1.25 1.25 0 0 0 1.25-1.25V11.5"/>`)
	eyeIcon          = icon(`<path d="M1.5 8s2.5-4 6.5-4 6.5 4 6.5 4-2.5 4-6.5 4-6.5-4-6.5-4Z"/><circle cx="8" cy="8" r="1.75"/>`)
	eyeOffIcon       = icon(`<path d="M2 2l12 12M6.7 6.7A1.75 1.75 0 0 0 9.3 9.3M4.2 4.9C2.6 6.1 1.5 8 1.5 8s2.5 4 6.5 4c1.3 0 2.5-.4 3.5-1M11.8 11.1C13.4 9.9 14.5 8 14.5 8s-2.5-4-6.5-4c-.7 0-1.4.1-2 .3"/>`)
	homeIcon         = icon(`<path d="M2.5 7.5 8 2.5l5.5 5M4 6.5V13a1 1 0 0 0 1 1h6a1 1 0 0 0 1-1V6.5"/>`)
	upFolderIcon     = icon(`<path d="M8 12.5v-9M4.5 7 8 3.5 11.5 7"/>`)
	pauseIcon        = icon(`<path d="M5.5 3.5v9M10.5 3.5v9"/>`)
	playIcon         = icon(`<path d="M5 3.5l7.5 4.5L5 12.5V3.5Z"/>`)
	dualPaneIcon     = icon(`<rect x="1.75" y="2.5" width="12.5" height="11" rx="1.6"/><path d="M8 2.5v11M4.2 6.6h2M9.8 9.4h2"/>`)
	laptopIcon       = icon(`<rect x="2.75" y="3" width="10.5" height="7.5" rx="1.2"/><path d="M1.5 12.5h13"/>`)
	stopIcon         = icon(`<rect x="4" y="4" width="8" height="8" rx="1.2"/>`)
	recIcon          = icon(`<circle cx="8" cy="8" r="5.5"/><circle cx="8" cy="8" r="2.4" fill="currentColor" stroke="none"/>`)
	keyIcon          = icon(`<circle cx="5.5" cy="8" r="2.75"/><path d="M8.25 8H14M12 8v2.2M14 8v1.8"/>`)
	tunnelIcon       = icon(`<path d="M2.5 5.5h8.5M8.5 3l2.5 2.5L8.5 8M13.5 10.5H5M7.5 8 5 10.5 7.5 13"/>`)
	snippetIcon      = icon(`<path d="M5.5 4.5 2 8l3.5 3.5M10.5 4.5 14 8l-3.5 3.5M9 3.5 7 12.5"/>`)
	backupIcon       = icon(`<path d="M8 2.5v7M5.2 6.8 8 9.6l2.8-2.8M3 10.5v2A1.5 1.5 0 0 0 4.5 14h7a1.5 1.5 0 0 0 1.5-1.5v-2"/>`)
)

// programIcons are the logos of programs a pane may run, by the name kerod
// gives the foreground program, its agent or its script's runtime.
var programIcons = map[string]*ui.SVG{}

func init() {
	for name, logo := range map[string]string{
		"claude": "claude", "codex": "openai", "gemini": "googlegemini", "opencode": "opencode",
		"amp": "amp", "cursor-agent": "cursor", "copilot": "githubcopilot", "qwen": "qwen",
		"kimi": "kimi", "cline": "cline",
		"node": "nodedotjs", "bun": "bun", "deno": "deno", "python": "python", "python3": "python",
		"vim": "vim", "nvim": "neovim", "git": "git", "docker": "docker",
	} {
		programIcons[name] = glyph("si-" + logo)
	}
	programIcons["pi"] = glyph("pi")
}

// programIcon is the logo of the pane's foreground program, as Claude's
// for Claude Code and Node.js's for a script node runs; the terminal's
// while the shell is in the foreground or the program has none; a globe
// for a browser.
func programIcon(p *proto.Pane) *ui.SVG {
	if p.Browser() {
		return globeIcon
	}
	if p.IsSSH() {
		return sshIcon
	}
	for _, name := range []string{p.Agent, p.Process, p.Runtime} {
		if i := programIcons[name]; i != nil {
			return i
		}
	}
	return terminalIcon
}

// agentColors are the colors of coding agents whose logos have one of
// their own, as Claude's orange; the others take the text's.
var agentColors = map[string]ui.Color{
	"claude": ui.Hex("#d97757"),
	"gemini": ui.Hex("#3186ff"),
}

// programColor is the color of a pane's program icon in the sidebar: a
// coding agent's own while it runs, the text's for another program, and
// faint once the shell is back in the foreground or the pane ended, as
// the Ended list shows the agents that stopped.
func programColor(pal *palette, p *proto.Pane) ui.Color {
	switch {
	case p.Status == proto.Exited:
		return pal.textFaint
	case p.IsSSH():
		if p.SSH.State == "disconnected" {
			return pal.textFaint
		}
		return pal.sshColor(p.SSH.Color, p.SSH.Name)
	case p.Agent != "":
		if col, ok := agentColors[p.Agent]; ok {
			return col
		}
		return pal.text
	case p.Process != "", p.Browser():
		return pal.textMuted
	}
	return pal.textFaint
}
