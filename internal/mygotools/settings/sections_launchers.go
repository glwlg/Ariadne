package settingsui

import (
	"strconv"
	"strings"
	"time"

	"fancun/internal/launchers"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ============================================================================
// Section: 自定义启动项 (shown when deps.Launchers != nil)
// ============================================================================

var launcherKindOptions = []string{
	string(launchers.LauncherApp),
	string(launchers.LauncherFile),
	string(launchers.LauncherFolder),
	string(launchers.LauncherURL),
	string(launchers.LauncherCommand),
}

func launcherKindLabel(kind string) string {
	switch launchers.LauncherKind(kind) {
	case launchers.LauncherApp:
		return "应用程序 (app)"
	case launchers.LauncherFile:
		return "本地文件 (file)"
	case launchers.LauncherFolder:
		return "文件夹 (folder)"
	case launchers.LauncherURL:
		return "网页链接 (url)"
	case launchers.LauncherCommand:
		return "命令脚本 (command)"
	default:
		return "应用程序 (app)"
	}
}

func launcherKindTag(kind launchers.LauncherKind) (string, mygoui.TagColor) {
	switch kind {
	case launchers.LauncherApp:
		return "应用", mygoui.TagPrimary
	case launchers.LauncherFile:
		return "文件", mygoui.TagBlue
	case launchers.LauncherFolder:
		return "文件夹", mygoui.TagOrange
	case launchers.LauncherURL:
		return "URL", mygoui.TagCyan
	case launchers.LauncherCommand:
		return "命令", mygoui.TagWarning
	default:
		return "启动项", mygoui.TagDefault
	}
}

func (c *controller) renderLaunchersSection(vs *viewSignals, syncOnUI func()) {
	if c.deps.Launchers == nil {
		mygoui.SectionCard("自定义启动项", "当前未挂载自定义启动项服务。", func() {
			ui.Text("请确认启动项服务已初始化。").Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted))
		}).Style(s.MinWidth(0))
		return
	}

	mygoui.SectionCard("新增 / 编辑启动项", "配置可通过启动器直接搜索并打开的应用、目录、网页或命令。", func() {
		ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("名称", func() {
				ui.TextInput(vs.launcherName).
					Placeholder("例如：研发文档 / 终端工具").
					OnChange(func() {
						c.stateMu.Lock()
						c.launcherName = vs.launcherName.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})

			renderLabeledField("启动类型", func() {
				ui.SelectNamed(vs.launcherKind, launcherKindOptions, launcherKindLabel).
					Label("启动类型").
					OnChange(func() {
						c.stateMu.Lock()
						c.launcherKind = vs.launcherKind.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("目标路径 / URL / 命令", func() {
				ui.TextInput(vs.launcherTarget).
					Placeholder(`例如：C:\Tools\app.exe 或 https://...`).
					OnChange(func() {
						c.stateMu.Lock()
						c.launcherTarget = vs.launcherTarget.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("附加参数（可选）", func() {
				ui.TextInput(vs.launcherArgs).
					Placeholder("命令或应用启动参数").
					OnChange(func() {
						c.stateMu.Lock()
						c.launcherArgs = vs.launcherArgs.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})

			renderLabeledField("工作目录（可选）", func() {
				ui.TextInput(vs.launcherWorkDir).
					Placeholder("执行时的工作目录").
					OnChange(func() {
						c.stateMu.Lock()
						c.launcherWorkDir = vs.launcherWorkDir.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("搜索关键词（逗号分隔，可选）", func() {
				ui.TextInput(vs.launcherKw).
					Placeholder("例如：docs, wiki, 文档").
					OnChange(func() {
						c.stateMu.Lock()
						c.launcherKw = vs.launcherKw.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Dynamic(func() {
			editing := strings.TrimSpace(vs.launcherEditID.Get()) != ""
			saveLabel := "添加启动项"
			if editing {
				saveLabel = "更新启动项"
			}
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
				mygoui.Button(saveLabel, mygoui.ButtonProps{
					Variant: mygoui.BtnPrimary,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Save(),
					OnClick: func() {
						c.handleSaveLauncher()
						syncOnUI()
					},
				})
				if editing {
					mygoui.Button("取消编辑", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						OnClick: func() {
							c.resetLauncherForm()
							syncOnUI()
						},
					})
				}
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("已配置启动项", "启用的启动项会实时出现在启动器检索结果中。", func() {
		ui.Dynamic(func() {
			items := vs.launcherItems.Get()
			st := vs.status.Get()

			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					ui.Text("可随时切换启用状态、编辑配置或删除不需要的条目。").Style(
						s.FontSize(12),
						s.TextColor(s.Palette.TextMuted),
						s.Grow(1),
						s.Basis(0),
						s.MinWidth(0),
					)
					mygoui.Tag(strconv.Itoa(len(items))+" 项", mygoui.TagInfo)
				})

				if len(items) == 0 {
					ui.Text("暂无自定义启动项，可在上方表单添加。").Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted))
					return
				}

				for _, entry := range items {
					item := entry
					enabledSig := ui.NewSignal(item.Enabled)
					kindText, kindColor := launcherKindTag(item.Kind)
					armed := st.deleteLauncherArmed == item.ID
					delLabel := "删除"
					if armed {
						delLabel = "确认删除"
					}

					ui.Row().Style(
						s.Padding(10, 12),
						s.Gap(10),
						s.Align(s.Center),
						s.Radius(6),
						s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(255, 255, 255, 0.03))),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border.Alpha(0.7)),
						s.AlignSelf(s.Stretch),
						s.MinWidth(0),
						s.NoShrink(true),
					).Children(func() {
						ui.Column().Style(s.Gap(4), s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
								ui.Text(mygoui.SingleLineText(item.Name)).Style(
									s.FontSize(13),
									s.FontWeight(s.Semibold),
									s.TextColor(s.Palette.Text),
									s.SingleLine(true),
									s.Ellipsis("…"),
								)
								mygoui.Tag(kindText, kindColor)
							})
							ui.Text(mygoui.SingleLineText(item.Target)).Style(
								s.FontSize(11.5),
								s.TextColor(s.Palette.TextMuted),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
							if len(item.Keywords) > 0 {
								ui.Row().Style(s.Gap(4), s.Wrap(true), s.MinWidth(0)).Children(func() {
									for _, kw := range item.Keywords {
										mygoui.Tag(kw, mygoui.TagDefault)
									}
								})
							}
						})

						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Switch(enabledSig, "").Label("启用 " + item.Name).Style(s.NoShrink(true)).OnChange(func() {
								c.handleToggleLauncherEnabled(item, enabledSig.Peek())
								syncOnUI()
							})
							mygoui.Button("编辑", mygoui.ButtonProps{
								Variant: mygoui.BtnDefault,
								Size:    mygoui.SizeSmall,
								OnClick: func() {
									c.loadLauncherIntoForm(item)
									syncOnUI()
								},
							})
							dangerButton(delLabel, armed, false, func() {
								c.handleDeleteLauncher(item)
								syncOnUI()
							})
						})
					})
				}
			})
		})
	}).Style(s.MinWidth(0))
}

func (c *controller) loadLauncherIntoForm(item launchers.Launcher) {
	c.stateMu.Lock()
	c.launcherEditID = item.ID
	c.launcherName = item.Name
	c.launcherKind = string(item.Kind)
	c.launcherTarget = item.Target
	c.launcherArgs = item.Arguments
	c.launcherWorkDir = item.WorkingDir
	c.launcherKw = strings.Join(item.Keywords, ", ")
	c.stateMu.Unlock()
	c.scheduleSync()
}

func (c *controller) resetLauncherForm() {
	c.stateMu.Lock()
	c.launcherEditID = ""
	c.launcherName = ""
	c.launcherKind = string(launchers.LauncherApp)
	c.launcherTarget = ""
	c.launcherArgs = ""
	c.launcherWorkDir = ""
	c.launcherKw = ""
	c.stateMu.Unlock()
	c.scheduleSync()
}

func parseKeywordsCSV(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '\n'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (c *controller) handleSaveLauncher() {
	if c.deps.Launchers == nil {
		c.toastError("自定义启动项服务不可用")
		return
	}
	c.stateMu.Lock()
	id := strings.TrimSpace(c.launcherEditID)
	name := strings.TrimSpace(c.launcherName)
	kind := launchers.LauncherKind(firstNonEmpty(c.launcherKind, string(launchers.LauncherApp)))
	target := strings.TrimSpace(c.launcherTarget)
	args := strings.TrimSpace(c.launcherArgs)
	workDir := strings.TrimSpace(c.launcherWorkDir)
	kw := parseKeywordsCSV(c.launcherKw)
	enabled := true
	if id != "" {
		for _, existing := range c.launcherItems {
			if existing.ID == id {
				enabled = existing.Enabled
				break
			}
		}
	}
	c.stateMu.Unlock()

	if name == "" {
		c.toastError("请填写启动项名称")
		return
	}
	if target == "" {
		c.toastError("请填写目标路径、URL 或命令")
		return
	}

	st := c.deps.Launchers.Upsert(launchers.Launcher{
		ID:         id,
		Name:       name,
		Kind:       kind,
		Target:     target,
		Arguments:  args,
		WorkingDir: workDir,
		Keywords:   kw,
		Enabled:    enabled,
	})
	c.stateMu.Lock()
	c.launcherItems = st.Items
	c.stateMu.Unlock()
	c.resetLauncherForm()

	if st.LastSaveError != "" {
		c.toastError("保存启动项失败：" + st.LastSaveError)
		return
	}
	if id != "" {
		c.toastSuccess("已更新启动项：" + name)
	} else {
		c.toastSuccess("已添加启动项：" + name)
	}
}

func (c *controller) handleToggleLauncherEnabled(item launchers.Launcher, on bool) {
	if c.deps.Launchers == nil {
		c.toastError("自定义启动项服务不可用")
		return
	}
	item.Enabled = on
	st := c.deps.Launchers.Upsert(item)
	c.stateMu.Lock()
	c.launcherItems = st.Items
	c.stateMu.Unlock()
	c.scheduleSync()
	if st.LastSaveError != "" {
		c.toastError("更新启动项失败：" + st.LastSaveError)
		return
	}
	if on {
		c.toastSuccess("已启用启动项：" + item.Name)
	} else {
		c.toastSuccess("已停用启动项：" + item.Name)
	}
}

func (c *controller) handleDeleteLauncher(item launchers.Launcher) {
	if c.deps.Launchers == nil {
		c.toastError("自定义启动项服务不可用")
		return
	}
	c.statusMu.Lock()
	armed := c.status.deleteLauncherArmed == item.ID
	if !armed {
		c.status.deleteLauncherArmed = item.ID
		c.statusMu.Unlock()

		c.mu.Lock()
		if c.deleteLauncherTimer != nil {
			c.deleteLauncherTimer.Stop()
		}
		c.deleteLauncherTimer = time.AfterFunc(armedWindowDuration, c.disarmDeleteLauncher)
		c.mu.Unlock()

		c.scheduleSync()
		c.toastWarning("再次点击以确认删除启动项：" + item.Name)
		return
	}
	c.status.deleteLauncherArmed = ""
	c.statusMu.Unlock()

	c.mu.Lock()
	if c.deleteLauncherTimer != nil {
		c.deleteLauncherTimer.Stop()
		c.deleteLauncherTimer = nil
	}
	c.mu.Unlock()

	st := c.deps.Launchers.Remove(item.ID)
	c.stateMu.Lock()
	c.launcherItems = st.Items
	editingSame := c.launcherEditID == item.ID
	c.stateMu.Unlock()
	if editingSame {
		c.resetLauncherForm()
	}
	c.scheduleSync()

	if st.LastSaveError != "" {
		c.toastError("删除启动项失败：" + st.LastSaveError)
		return
	}
	c.toastSuccess("已删除启动项：" + item.Name)
}

func (c *controller) disarmDeleteLauncher() {
	c.mu.Lock()
	c.deleteLauncherTimer = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.deleteLauncherArmed = ""
	c.statusMu.Unlock()
	c.scheduleSync()
}
