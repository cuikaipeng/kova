package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kero/internal/proto"

	"kero/locales"
)

// mcpUIState holds Settings › Agents MCP policy & audit log state.
type mcpUIState struct {
	loaded            bool
	policy            proto.MCPPolicy
	activities        []proto.MCPActivityEntry
	filterProfile     string
	lastFilterProfile string
}

func (a *App) handleMCPApproval(req proto.MCPApprovalRequest) {
	if req.ID == "" {
		return
	}
	if slices.ContainsFunc(a.mcpApprovals, func(o proto.MCPApprovalRequest) bool { return o.ID == req.ID }) {
		return
	}
	a.mcpApprovals = append(a.mcpApprovals, req)
	a.showWindow()
}

func (a *App) decideMCPApproval(id, decision string) {
	a.mcpApprovals = slices.DeleteFunc(a.mcpApprovals, func(o proto.MCPApprovalRequest) bool { return o.ID == id })
	if cl := a.local().cl; cl != nil {
		cl.Go("mcp.approval.decide", proto.MCPApprovalDecision{ID: id, Decision: decision}, nil)
	}
	a.refreshMCPState()
}

func (a *App) refreshMCPState() {
	cl := a.local().cl
	if cl == nil {
		return
	}
	filterID := a.ss.mcp.filterProfile
	go func() {
		var pol proto.MCPPolicy
		_ = cl.Call("mcp.policy.get", nil, &pol)
		var acts []proto.MCPActivityEntry
		_ = cl.Call("mcp.activity.list", proto.MCPActivityListParams{ProfileID: filterID, Limit: 60}, &acts)
		a.updateBoth(func() {
			a.ss.mcp.loaded = true
			a.ss.mcp.policy = pol
			a.ss.mcp.activities = acts
		})
	}()
}

// mcpApprovalView renders the top-most pending MCP agent approval dialog.
func (a *App) mcpApprovalView(c *ui.Context, pal *palette) {
	if len(a.mcpApprovals) == 0 {
		a.mcpDialogID = ""
		a.mcpDialogOpen = false
		return
	}
	req := a.mcpApprovals[0]
	if a.mcpDialogID != req.ID {
		a.mcpDialogID = req.ID
		a.mcpDialogOpen = true
	}
	var chosen string

	riskColor := pal.accent
	riskLabel := locales.McpRiskRead()
	switch req.Risk {
	case "high":
		riskColor = pal.danger
		riskLabel = locales.McpRiskHigh()
	case "modify":
		riskColor = pal.attention
		riskLabel = locales.McpRiskModify()
	}

	ui.DialogBase(c.Key("mcp-approval-"+req.ID), &a.mcpDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(pal.overlay).Center()
		floating(panel.Width(520).Padding(20).Gap(12).Radius(14).Background(pal.popover), pal).Label(locales.McpApprovalTitle())

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, sshIcon).Size(16, 16).TextColor(riskColor).Shrink(0)
			ui.Text(c, locales.McpApprovalTitle()).FontSize(15).FontWeight(650).TextColor(pal.text).Grow(1).MinWidth(0)
			ui.Row(c.Key("risk-pill")).Height(20).Padding(0, 8).Radius(6).AlignItems(ui.Center).Background(riskColor.Alpha(0.14)).Children(func() {
				ui.Text(c, riskLabel).FontSize(11).FontWeight(600).TextColor(riskColor).SingleLine()
			})
		})

		meta := fmt.Sprintf("%s · %s", req.Agent, req.Tool)
		if len(req.Targets) > 0 {
			meta += " → " + strings.Join(req.Targets, ", ")
		}
		ui.Text(c, meta).FontSize(12.5).TextColor(pal.textMuted).LineHeight(1.35)

		if req.Task != "" {
			ui.Text(c, locales.McpApprovalTask(req.Task)).FontSize(12.5).FontWeight(500).TextColor(pal.text).LineHeight(1.35)
		}

		if req.Command != "" {
			ui.Scroll(c.Key("cmd-scroll")).MaxHeight(140).Radius(8).Background(pal.chip).Padding(10, 12).Children(func() {
				ui.Text(c, req.Command).Font("monospace").FontSize(12).TextColor(pal.text).LineHeight(1.45).Selectable()
			})
		}

		ui.Row(c).Gap(8).Justify(ui.End).Padding(4, 0, 0, 0).Children(func() {
			if fieldButton(c, "mcp-deny", locales.McpDeny(), false, pal) {
				chosen = "deny"
			}
			if req.Risk != "high" {
				if fieldButton(c, "mcp-always", locales.McpAllowAlways(), false, pal) {
					chosen = "allow_always"
				}
				if fieldButton(c, "mcp-hour", locales.McpAllowHour(), false, pal) {
					chosen = "allow_hour"
				}
			}
			if fieldButton(c, "mcp-once", locales.McpAllowOnce(), true, pal) {
				chosen = "allow_once"
			}
		})
	})

	if !a.mcpDialogOpen && chosen == "" {
		chosen = "deny"
	}
	if chosen != "" {
		a.mcpDialogID = ""
		a.mcpDialogOpen = false
		a.decideMCPApproval(req.ID, chosen)
	}
}

// mcpSettingsSection renders the SSH MCP Server configuration, trusted agents
// allowlist, and filterable per-server Agent Activity Audit Log in Settings › Agents.
func (a *App) mcpSettingsSection(c *ui.Context, pal *palette) {
	a.ensureSSHProfiles()
	m := &a.ss.mcp
	if !m.loaded {
		m.loaded = true
		m.policy.Enabled = true
		a.refreshMCPState()
	}

	settingsGroup(c, pal, locales.McpSectionTitle(), locales.McpSectionDetail(), func() {
		settingRow(c, pal, locales.McpEnableRow(), locales.McpEnableDetail(), func() {
			toggle(c.Key("mcp-on"), &m.policy.Enabled, pal).OnChange(func() {
				if cl := a.local().cl; cl != nil {
					v := m.policy.Enabled
					cl.Go("mcp.policy.update", proto.MCPPolicyUpdateParams{Enabled: &v}, nil)
				}
			})
		})

		if len(m.policy.AllowedAgents) > 0 {
			for _, ag := range m.policy.AllowedAgents {
				agent := ag.Agent
				detail := locales.McpAllowAlways()
				if !ag.Always && ag.ExpiresAt > 0 {
					rem := time.Until(time.UnixMilli(ag.ExpiresAt)).Round(time.Minute)
					if rem < time.Minute {
						rem = time.Minute
					}
					detail = locales.McpAllowExpires(int(rem / time.Minute))
				}
				settingRow(c, pal, agent, detail, func() {
					if fieldButton(c, "revoke-"+agent, locales.McpRevoke(), false, pal) {
						if cl := a.local().cl; cl != nil {
							cl.Go("mcp.policy.update", proto.MCPPolicyUpdateParams{RevokeAgent: agent}, nil)
						}
						a.refreshMCPState()
					}
				})
			}
		}
	})

	codeBlock(c, pal, "# Claude Code\nclaude mcp add kova -- kova mcp --agent claude-code\n# Codex / Cursor / Gemini CLI (stdio command)\nkova mcp --agent codex")

	settingsGroup(c, pal, locales.McpActivityTitle(), locales.McpActivityDetail(), func() {
		ui.Row(c.Key("act-bar")).Gap(8).Padding(8, 0).AlignItems(ui.Center).Children(func() {
			opts := []string{""}
			labels := map[string]string{"": locales.McpActivityAllServers()}
			for _, p := range a.sshProfiles {
				opts = append(opts, p.ID)
				labels[p.ID] = p.EffectiveName()
			}
			if m.filterProfile != m.lastFilterProfile {
				m.lastFilterProfile = m.filterProfile
				a.refreshMCPState()
			}
			popup(c, "act-filter", &m.filterProfile, opts, func(id string) string {
				if l, ok := labels[id]; ok {
					return l
				}
				return locales.McpActivityAllServers()
			}, 200, pal)
			ui.Spacer(c)
			if fieldButton(c, "act-refresh", locales.SftpRefresh(), false, pal) {
				a.refreshMCPState()
			}
		})

		if len(m.activities) == 0 {
			settingRow(c, pal, locales.McpActivityEmpty(), "", func() {})
			return
		}
		for _, act := range m.activities {
			col := metricColor("green", pal)
			switch act.Outcome {
			case "denied":
				col = pal.attention
			case "error":
				col = pal.danger
			case "logged":
				col = pal.accent
			}
			ui.Column(c.Key("act-"+act.ID)).Padding(8, 0).Gap(3).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					title := act.Task
					if title == "" {
						title = act.Tool
					}
					ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					ui.Row(c.Key("out")).Height(17).Padding(0, 6).Radius(5).AlignItems(ui.Center).Background(col.Alpha(0.14)).Children(func() {
						ui.Text(c, act.Outcome).Font("monospace").FontSize(10).FontWeight(600).TextColor(col).SingleLine()
					})
					ui.Text(c, formatModTime(act.Timestamp)).Font("monospace").FontSize(10.5).TextColor(pal.textFaint).SingleLine()
				})
				meta := act.Agent
				if act.ProfileName != "" {
					meta += " · " + act.ProfileName
				}
				if act.Command != "" {
					meta += " · " + act.Command
				}
				ui.Text(c, meta).Font("monospace").FontSize(11).TextColor(pal.textMuted).SingleLine().Ellipsis("…").Tooltip(meta)
			})
		}
	})
}
