package workdocsui

import (
	"fmt"
	"runtime"
	"strconv"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
)

const (
	settingsTabConnect = "connect"
	settingsTabPolicy  = "policy"
	settingsTabDict    = "dict"
	settingsTabRulesAI = "rules_ai"
	settingsTabStats   = "stats"
	settingsTabAudit   = "audit"
	settingsTabGeneral = "general"
)

func settingsTabTitle(tab string) string {
	switch tab {
	case settingsTabSafeDesk:
		return "脱敏入口与截图"
	case settingsTabMirror:
		return "安全镜像与还原"
	case settingsTabCompliance:
		return "合规自证日志"
	case settingsTabPolicy:
		return "网络与安全"
	case settingsTabDict:
		return "脱敏词典"
	case settingsTabRulesAI:
		return "识别与本地 AI"
	case settingsTabStats:
		return "统计概览"
	case settingsTabAudit:
		return "审计与快照"
	case settingsTabGeneral:
		return "通用与集成"
	default:
		return "Agent 接入"
	}
}

func (c *controller) openSettings(tab string) {
	if tab != "" {
		c.settingsTab = tab
	} else if c.settingsTab == "" {
		c.settingsTab = settingsTabConnect
	}
	c.closeAllTopMenus()
	c.wsMenuOpen = false
	c.page = pageSettings
	if c.settingsTab == settingsTabPolicy && c.deps.Service != nil {
		cfg := c.deps.Service.MCPConfig()
		c.mcpPortDraft = strconv.Itoa(cfg.Port)
		c.mcpSnapDraft = strconv.Itoa(cfg.SnapshotKeep)
	}
	c.invalidate()
}

func (c *controller) renderSettingsPage(ctx *ui.Context) {
	if c.deps.Service == nil {
		return
	}
	if c.settingsTab == "" {
		c.settingsTab = settingsTabConnect
	}
	st := c.deps.Service.MCPStatus()
	cfg := c.deps.Service.MCPConfig()
	audits := c.deps.Service.Audits(160)
	stats := c.deps.Service.Stats("")
	policies := c.deps.Service.DirPolicies()
	lmStatus := c.deps.Service.LocalModelStatus()
	lmCfg := c.deps.Service.LocalModelConfig()

	deniedDirs := 0
	for _, p := range policies {
		if p.Access == wd.AccessDeny {
			deniedDirs++
		}
	}

	ui.Row(ctx).Fill().Grow(1).MinHeight(0).AlignItems(ui.Stretch).Background(pal.listBg).Children(func() {
		c.renderSettingsSidebar(ctx, st, cfg, len(audits), stats, deniedDirs, lmStatus.Ready && lmCfg.Enabled)

		ui.Column(ctx).Fill().Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			switch c.settingsTab {
			case settingsTabSafeDesk:
				c.renderSettingsSafeDeskTab(ctx)
			case settingsTabMirror:
				c.renderSettingsMirrorTab(ctx)
			case settingsTabCompliance:
				c.renderSettingsComplianceTab(ctx)
			case settingsTabPolicy:
				c.renderMCPPolicyTab(ctx, st, cfg, stats)
			case settingsTabDict:
				c.renderSettingsDictTab(ctx)
			case settingsTabRulesAI:
				c.renderSettingsRulesAITab(ctx)
			case settingsTabStats:
				c.renderMCPStatsTab(ctx, st, cfg)
			case settingsTabAudit:
				c.renderMCPAuditTab(ctx, audits)
			case settingsTabGeneral:
				c.renderSettingsGeneralTab(ctx)
			default:
				c.renderMCPConnectTab(ctx, st, cfg)
			}
		})
	})
}

func (c *controller) renderSettingsSidebar(
	ctx *ui.Context,
	st wd.MCPStatus,
	cfg wd.MCPConfig,
	auditCount int,
	stats wd.ServiceStats,
	deniedDirs int,
	localAIActive bool,
) {
	ui.Column(ctx).
		Width(232).FillHeight().Shrink(0).
		Padding(14, 12, 12, 12).Gap(12).
		Background(pal.rail).
		BorderWidth(0, 1, 0, 0).BorderColor(pal.border).
		Children(func() {
			// Back to document workspace button
			backBtn := ui.Row(ctx.Key("settings-back-btn")).
				Height(34).Padding(0, 10).Gap(7).Radius(7).
				Background(pal.canvas).Border(1, pal.borderStrong).
				AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer).Shrink(0)
			if backBtn.Hovered() {
				backBtn.Background(pal.selected).BorderColor(pal.accentBorder)
			}
			backBtn.Children(func() {
				ui.Icon(ctx, lucide.ArrowLeft()).Size(14, 14).TextColor(pal.accent)
				ui.Text(ctx, "返回文档台").FontSize(12.5).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
				ui.Row(ctx).Height(18).Padding(0, 5).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(ctx, "Esc").Font(mygoui.MonoFont).FontSize(10).TextColor(pal.inkMuted).SingleLine()
				})
			})
			if backBtn.Clicked() {
				c.page = pageWorkspace
				c.invalidate()
			}

			// Compact live MCP service status card
			ui.Column(ctx).
				Padding(11, 12).Gap(7).Radius(9).
				Background(pal.canvas).Border(1, pal.border).AlignSelf(ui.Stretch).Shrink(0).
				Children(func() {
					dotCol := pal.inkMuted
					stateLbl := "已停止"
					if st.Running {
						dotCol = pal.statusDot
						stateLbl = "运行中"
					}
					ui.Row(ctx).Gap(7).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Box(ctx).Size(8, 8).Radius(4).Background(dotCol).Shrink(0)
						ui.Text(ctx, "MCP 服务").FontSize(13).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						if obsidianToggle(ctx.Key("mcp-enable-sw"), cfg.Enabled, false).Clicked() {
							next := cfg
							next.Enabled = !next.Enabled
							_ = c.deps.Service.UpdateMCPConfig(next)
							if next.Enabled {
								c.showToast("已启动 MCP 服务")
							} else {
								c.showToast("已停止 MCP 服务")
							}
						}
					})
					ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Text(ctx, stateLbl).FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
						if cfg.AllowLAN && st.Running {
							ui.Row(ctx).Height(17).Padding(0, 5).Radius(3).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Children(func() {
								ui.Text(ctx, "LAN").FontSize(9).FontWeight(700).TextColor(pal.accentText).SingleLine()
							})
						}
						ui.Box(ctx).Grow(1)
						ui.Text(ctx, fmt.Sprintf(":%d", st.Port)).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine()
					})
					if st.LastError != "" {
						ui.Text(ctx, st.LastError).FontSize(10).TextColor(pal.crimson).SingleLine().Ellipsis("…")
					}
				})

			// Grouped Settings Navigation
			ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Children(func() {
				ui.Column(ctx).Gap(12).AlignSelf(ui.Stretch).Children(func() {
					navItem := func(id, label string, icon *ui.SVG, badge string, badgeAccent bool) {
						active := c.settingsTab == id
						row := ui.Row(ctx.Key("set-nav-"+id)).
							Height(34).Padding(0, 10).Gap(9).Radius(7).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).AlignSelf(ui.Stretch)
						if active {
							row.Background(pal.accentBg).Border(1, pal.accentBorder)
						} else if row.Hovered() {
							row.Background(pal.hover)
						}
						row.Children(func() {
							fg := pal.inkSecondary
							icCol := pal.inkSecondary
							fw := 500
							if active {
								fg = pal.accentText
								icCol = pal.accent
								fw = 600
							}
							ui.Icon(ctx, icon).Size(15, 15).TextColor(icCol)
							ui.Text(ctx, label).FontSize(13).FontWeight(fw).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
							if badge != "" {
								bBg, bFg := pal.subtle, pal.inkMuted
								if badgeAccent {
									bBg, bFg = pal.emeraldBg, pal.emerald
								} else if active {
									bBg, bFg = pal.canvas, pal.accentText
								}
								ui.Row(ctx).Height(18).Padding(0, 6).Radius(9).Background(bBg).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(ctx, badge).Font(mygoui.MonoFont).FontSize(10).FontWeight(600).TextColor(bFg).SingleLine()
								})
							}
						})
						if row.Clicked() {
							c.settingsTab = id
							if id == settingsTabPolicy {
								c.mcpPortDraft = strconv.Itoa(cfg.Port)
								c.mcpSnapDraft = strconv.Itoa(cfg.SnapshotKeep)
							}
							c.invalidate()
						}
					}

					navGroup := func(title string, items func()) {
						ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, title).FontSize(11).FontWeight(600).TextColor(pal.inkMuted).Padding(0, 10, 3, 10)
							items()
						})
					}

					navGroup("安全工作台", func() {
						navItem(settingsTabSafeDesk, "脱敏入口与截图", lucide.ShieldCheck(), "", false)
						mirrorSt := c.deps.Service.SafeMirrorStatus()
						mBadge := ""
						if mirrorSt.Running {
							mBadge = "ON"
						}
						navItem(settingsTabMirror, "安全镜像与还原", lucide.FolderSync(), mBadge, mirrorSt.Running)
					})

					navGroup("隐私与脱敏", func() {
						dictBadge := ""
						if stats.DictionaryCount > 0 {
							dictBadge = fmt.Sprintf("%d", stats.DictionaryCount)
						}
						navItem(settingsTabDict, "脱敏词典", lucide.Shield(), dictBadge, false)
						aiBadge := ""
						if localAIActive {
							aiBadge = "AI"
						}
						navItem(settingsTabRulesAI, "识别与本地 AI", lucide.Sparkles(), aiBadge, localAIActive)
					})

					navGroup("AI 与 MCP", func() {
						navItem(settingsTabConnect, "Agent 接入", lucide.Plug(), "", false)
						deniedBadge := ""
						if deniedDirs > 0 {
							deniedBadge = fmt.Sprintf("%d", deniedDirs)
						}
						navItem(settingsTabPolicy, "网络与安全", lucide.SlidersHorizontal(), deniedBadge, false)
					})

					navGroup("洞察与审计", func() {
						navItem(settingsTabStats, "统计概览", lucide.BarChart3(), "", false)
						cmpSum := c.deps.Service.ComplianceSummary()
						cmpBadge := ""
						if cmpSum.TotalEvents > 0 {
							cmpBadge = fmt.Sprintf("%d", cmpSum.TotalEvents)
						}
						navItem(settingsTabCompliance, "合规自证日志", lucide.FileCheck2(), cmpBadge, false)
						auditBadge := ""
						if auditCount > 0 {
							auditBadge = fmt.Sprintf("%d", auditCount)
						}
						navItem(settingsTabAudit, "审计与快照", lucide.ScrollText(), auditBadge, false)
					})

					navGroup("常规", func() {
						navItem(settingsTabGeneral, "通用与集成", lucide.Settings(), "", false)
					})
				})
			})

			// Clean bottom inventory footer
			ui.Row(ctx).
				Padding(10, 8, 0, 8).Gap(6).AlignItems(ui.Center).
				BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Shrink(0).
				Children(func() {
					ui.Icon(ctx, lucide.Database()).Size(12, 12).TextColor(pal.inkMuted)
					ui.Text(ctx, fmt.Sprintf("索引 %s 份 · 词典 %d 条", formatCompactInt(stats.TotalDocs), stats.DictionaryCount)).
						FontSize(11).TextColor(pal.inkMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
		})
}

func (c *controller) renderSettingsGeneralTab(ctx *ui.Context) {
	workspaces := c.deps.Service.Workspaces()

	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Background(pal.listBg).Children(func() {
		ui.Column(ctx).Padding(22, 28, 28, 28).Gap(18).AlignSelf(ui.Stretch).Children(func() {
			// Page header
			ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, "通用与集成").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary)
				ui.Text(ctx, "集中管理已挂载工作区、系统级转发集成与常用键盘快捷键").FontSize(12).TextColor(pal.inkMuted)
			})

			// Card 1: Mounted Workspaces Management
			ui.Column(ctx).
				Padding(18, 20).Gap(12).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).Height(28).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.FolderCog()).Size(15, 15).TextColor(pal.accent)
						ui.Text(ctx, fmt.Sprintf("已挂载工作区 (%d)", len(workspaces))).FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						if obsidianButton(ctx.Key("gen-mount-ws"), "+ 挂载工作文件夹", true).Height(28).Clicked() {
							c.pickAndMountWorkspace()
						}
					})

					if len(workspaces) == 0 {
						ui.Row(ctx).Padding(14, 14).Radius(7).Background(pal.listBg).Border(1, pal.border).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "尚未挂载任何工作文档文件夹，点击右上角「+ 挂载工作文件夹」即可原位接入。").FontSize(12).TextColor(pal.inkMuted)
						})
					} else {
						for _, ws := range workspaces {
							ws := ws
							isActive := ws.ID == c.activeWorkspaceID
							ui.Row(ctx.Key("gen-ws-"+ws.ID)).
								Padding(10, 12).Gap(10).Radius(8).
								Background(pal.listBg).Border(1, pal.border).
								AlignItems(ui.Center).AlignSelf(ui.Stretch).
								Children(func() {
									dotCol := pal.borderStrong
									if isActive {
										dotCol = pal.accent
									}
									ui.Box(ctx).Size(8, 8).Radius(4).Background(dotCol).Shrink(0)
									ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Row(ctx).Gap(6).AlignItems(ui.Center).Children(func() {
											ui.Text(ctx, ws.Name).FontSize(13).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
											if ws.IsOneDrive {
												ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.cobaltBg).Border(1, pal.cobaltBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
													ui.Text(ctx, "OneDrive").FontSize(10).FontWeight(600).TextColor(pal.cobaltText).SingleLine()
												})
											}
											if isActive {
												ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
													ui.Text(ctx, "当前").FontSize(10).FontWeight(600).TextColor(pal.accentText).SingleLine()
												})
											}
										})
										ui.Text(ctx, ws.RootPath).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
									})

									ui.Row(ctx).Height(22).Padding(0, 8).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Shrink(0).Children(func() {
										ui.Text(ctx, fmt.Sprintf("%d 份文档", ws.DocCount)).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkSecondary).SingleLine()
									})

									if obsidianButton(ctx.Key("gen-ws-ref-"+ws.ID), "刷新索引", false).Height(26).Clicked() {
										go func(wsID, name string) {
											_ = c.deps.Service.IndexWorkspace(wsID)
											c.showToast("已刷新工作区「" + name + "」")
										}(ws.ID, ws.Name)
									}

									if !isActive {
										if obsidianButton(ctx.Key("gen-ws-open-"+ws.ID), "切换", false).Height(26).Clicked() {
											c.switchWorkspaceTabs(c.activeWorkspaceID, ws.ID)
											c.activeWorkspaceID = ws.ID
											c.page = pageWorkspace
											c.persistUIState()
											c.invalidate()
										}
									}

									if c.unmountConfirmID == ws.ID {
										confirmRm := ui.Row(ctx.Key("gen-ws-rm-ok-"+ws.ID)).Height(26).Padding(0, 9).Radius(5).Background(pal.crimson).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
										confirmRm.Children(func() {
											ui.Text(ctx, "确认解绑").FontSize(11).FontWeight(600).TextColor(pal.white).SingleLine()
										})
										if confirmRm.Clicked() {
											c.unmountConfirmID = ""
											_ = c.deps.Service.RemoveWorkspace(ws.ID)
											if c.activeWorkspaceID == ws.ID {
												c.switchWorkspaceTabs(ws.ID, "")
												c.activeWorkspaceID = ""
												c.persistUIState()
											}
											c.showToast("已解绑工作区（本地文件完好保留）")
										}
									} else {
										rmBtn := ui.Row(ctx.Key("gen-ws-rm-"+ws.ID)).Height(26).Padding(0, 9).Radius(5).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
										if rmBtn.Hovered() {
											rmBtn.Background(pal.crimsonBg).BorderColor(pal.crimsonBorder)
										}
										rmBtn.Children(func() {
											ui.Text(ctx, "解绑").FontSize(11).FontWeight(500).TextColor(pal.crimson).SingleLine()
										})
										if rmBtn.Clicked() {
											c.unmountConfirmID = ws.ID
											c.invalidate()
										}
									}
								})
						}
					}
				})

			// Card 2: System Integration (Windows WeChat Share Target + Storage Policy)
			if runtime.GOOS == "windows" {
				st := c.ensureShareTargetStatusAsync()
				ui.Column(ctx).
					Padding(18, 20).Gap(12).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					AlignSelf(ui.Stretch).
					Children(func() {
						ui.Row(ctx).Height(28).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.Share2()).Size(15, 15).TextColor(pal.accent)
							ui.Text(ctx, "系统集成").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						})
						ui.Row(ctx).Padding(10, 0, 0, 0).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
							ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Row(ctx).Gap(7).AlignItems(ui.Center).Children(func() {
									ui.Text(ctx, "微信「转发到其他应用」归档目标").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
									if st.Registered {
										ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.emeraldBg).AlignItems(ui.Center).Shrink(0).Children(func() {
											ui.Text(ctx, "已就绪").FontSize(10).FontWeight(600).TextColor(pal.emerald).SingleLine()
										})
									}
								})
								ui.Text(ctx, "注册后可在微信消息/文件右键「转发 → 其他应用 → 方寸工作文档」，一键选择工作区目录归档。").FontSize(11).TextColor(pal.inkMuted)
							})
							btnLbl := "立即注册"
							if st.Registered {
								btnLbl = "重新注册"
							}
							if obsidianButton(ctx.Key("gen-share-reg"), btnLbl, !st.Registered).Height(28).Clicked() {
								go func() {
									next, err := c.deps.Service.RegisterShareTarget()
									c.mu.Lock()
									c.shareTargetStatus = next
									c.shareStatusQueried = true
									c.mu.Unlock()
									if err != nil {
										c.showToast(err.Error())
									} else {
										c.showToast("已注册微信「转发 → 其他应用 → 方寸工作文档」")
									}
								}()
							}
						})
					})
			}

			// Card 3: Keyboard Shortcuts Reference (clean 2-column aligned grid)
			ui.Column(ctx).
				Padding(18, 20).Gap(12).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).Height(28).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.Keyboard()).Size(15, 15).TextColor(pal.accent)
						ui.Text(ctx, "常用快捷键").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
					})

					shortcuts := []struct {
						keys string
						desc string
					}{
						{"Ctrl + ,", "打开 / 关闭设置中心"},
						{"Ctrl + K / Ctrl + F", "聚焦全局文档搜索"},
						{"Ctrl + Shift + M", "切换原文 / 脱敏视角"},
						{"Ctrl + Shift + D", "快速新增敏感词"},
						{"Ctrl + Shift + C", "复制当前文档脱敏文本"},
						{"Ctrl + M", "移动所选文档到目标目录"},
						{"Ctrl + W", "关闭当前文档标签页"},
						{"Esc", "返回文档台 / 关闭当前弹框"},
					}
					for i := 0; i < len(shortcuts); i += 2 {
						ui.Row(ctx).Gap(10).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
							for j := i; j < i+2 && j < len(shortcuts); j++ {
								sc := shortcuts[j]
								ui.Row(ctx).
									Grow(1).MinWidth(0).Padding(8, 12).Gap(10).Radius(7).
									Background(pal.listBg).Border(1, pal.border).
									AlignItems(ui.Center).AlignSelf(ui.Stretch).
									Children(func() {
										ui.Text(ctx, sc.desc).FontSize(12).TextColor(pal.inkPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
										ui.Row(ctx).Height(22).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.borderStrong).AlignItems(ui.Center).Shrink(0).Children(func() {
											ui.Text(ctx, sc.keys).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.inkSecondary).SingleLine()
										})
									})
							}
						})
					}
				})
		})
	})
}
