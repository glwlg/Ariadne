package apitestingui

import (
	"strings"

	"fancun/internal/apitesting"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (w *workbench) renderDialogs() {
	w.renderUnsavedSwitchDialog()
	w.renderCurlImportDialog()
	w.renderCollectionSettingsDialog()
}

func (w *workbench) renderUnsavedSwitchDialog() {
	ui.Dialog(w.unsavedDialogOpenSig, func(panel ui.Element) {
		panel.Style(
			s.Width(420),
			s.Padding(18),
			s.Gap(14),
			s.Radius(12),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
		)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(lucide.AlertTriangle()).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Warning))
			ui.Text("存在未保存的修改").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))
		})
		ui.Text("当前集合有尚未保存的更改。切换集合前，请选择保存修改、放弃修改或取消切换。").Style(
			s.FontSize(13),
			s.TextColor(s.Palette.TextMuted),
		)
		ui.Row().Style(s.Gap(8), s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
			mygoui.Button("取消", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeMiddle,
				OnClick: w.cancelPendingCollectionSwitchUI,
			})
			mygoui.Button("放弃修改", mygoui.ButtonProps{
				Variant: mygoui.BtnDanger,
				Size:    mygoui.SizeMiddle,
				OnClick: w.discardAndSwitchCollectionUI,
			})
			mygoui.Button("保存并切换", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeMiddle,
				OnClick: w.saveAndSwitchCollectionUI,
			})
		})
	})
}

func (w *workbench) renderCurlImportDialog() {
	hasErrMemo := ui.NewMemo(func() bool { return strings.TrimSpace(w.curlErrorSig.Get()) != "" })

	ui.Dialog(w.curlDialogOpenSig, func(panel ui.Element) {
		panel.Style(
			s.Width(600),
			s.MaxWidth(680),
			s.Padding(18),
			s.Gap(12),
			s.Radius(12),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
		)
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Icon(lucide.Terminal()).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Accent))
			ui.Text("从 cURL 导入请求").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
			mygoui.ActionIcon(lucide.X(), mygoui.ActionIconProps{
				Size:  mygoui.SizeSmall,
				Title: "关闭",
				OnClick: func() {
					w.curlDialogOpenSig.Set(false)
				},
			})
		})
		ui.Text("粘贴完整的 curl 命令（支持多行 \\ 续行、Header、Basic Auth、JSON / GraphQL / Form / Multipart、-k / -L / --max-time）。").Style(
			s.FontSize(12),
			s.TextColor(s.Palette.TextMuted),
		)
		ui.TextArea(w.curlInputSig).
			Placeholder("curl -X POST 'https://api.example.com/v1/items' \\\n  -H 'Authorization: Bearer token' \\\n  -H 'Content-Type: application/json' \\\n  --data-raw '{\"name\":\"demo\"}'").
			Lines(6, 12).
			Label("cURL 命令输入").
			OnChange(func() {
				w.curlErrorSig.Set("")
			}).
			Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))

		ui.Show(hasErrMemo, func() {
			ui.Text(w.curlErrorSig).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
		})

		ui.Row().Style(s.Gap(8), s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
			mygoui.Button("取消", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeMiddle,
				OnClick: func() {
					w.curlDialogOpenSig.Set(false)
				},
			})
			mygoui.Button("覆盖当前请求", mygoui.ButtonProps{
				Variant: mygoui.BtnFilled,
				Size:    mygoui.SizeMiddle,
				OnClick: func() {
					w.applyCurlImportUI(false)
				},
			})
			mygoui.Button("新建请求并导入", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeMiddle,
				Icon:    lucide.Plus(),
				OnClick: func() {
					w.applyCurlImportUI(true)
				},
			})
		})
	})
}

func (w *workbench) renderCollectionSettingsDialog() {
	ui.Dialog(w.colSettingsOpenSig, func(panel ui.Element) {
		panel.Style(
			s.Width(640),
			s.MaxWidth(720),
			s.Padding(18),
			s.Gap(12),
			s.Radius(12),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
		)
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Icon(lucide.Settings()).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Accent))
			ui.Text("集合配置（默认认证与公共请求头）").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
			mygoui.ActionIcon(lucide.X(), mygoui.ActionIconProps{
				Size:  mygoui.SizeSmall,
				Title: "关闭",
				OnClick: func() {
					w.colSettingsOpenSig.Set(false)
				},
			})
		})

		// Collection Name
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("集合名称").Style(s.Width(72), s.NoShrink(true), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
			ui.TextInput(w.colSettingsNameSig).
				Placeholder("集合名称").
				Label("集合名称").
				OnChange(w.commitCollectionSettingsUI).
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(12.5))
		})

		// Collection Auth
		mygoui.SectionCard("集合默认认证 (Collection Auth)", "请求选择「继承集合」时生效，支持 {{变量}} 引用", func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("认证方式").Style(s.Width(72), s.NoShrink(true), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
				ui.SelectNamed(w.colAuthTypeSig, colAuthModeValues, authModeLabel).
					Label("集合认证方式").
					OnChange(w.commitCollectionSettingsUI).
					Style(s.Grow(1), s.MinWidth(0))
			})
			ui.DynamicOn(w.colAuthTypeSig.Get, func(mode string) {
				switch mode {
				case "bearer":
					ui.TextInput(w.colAuthTokenSig).
						Placeholder("Bearer Token，推荐填写 {{token}}").
						Label("集合 Bearer Token").
						OnChange(w.commitCollectionSettingsUI).
						Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
				case "basic":
					ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
						ui.TextInput(w.colAuthUserSig).
							Placeholder("用户名").
							Label("集合 Basic 用户名").
							OnChange(w.commitCollectionSettingsUI).
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(12))
						ui.TextInput(w.colAuthPassSig).
							Placeholder("密码或 {{password}}").
							Password(true).
							Label("集合 Basic 密码").
							OnChange(w.commitCollectionSettingsUI).
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(12))
					})
				case "apikey":
					ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
							ui.TextInput(w.colAuthKeySig).
								Placeholder("X-API-Key").
								Label("集合 API Key 名称").
								OnChange(w.commitCollectionSettingsUI).
								Style(s.Grow(1), s.MinWidth(0), s.Font(mygoui.MonoFont), s.FontSize(12))
							ui.SelectNamed(w.colAuthInSig, apiKeyInValues, apiKeyInLabel).
								Label("集合 API Key 位置").
								OnChange(w.commitCollectionSettingsUI).
								Style(s.Width(120), s.NoShrink(true))
						})
						ui.TextInput(w.colAuthValSig).
							Placeholder("Value 或 {{apiKey}}").
							Label("集合 API Key 值").
							OnChange(w.commitCollectionSettingsUI).
							Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
					})
				default:
					ui.Text("当前集合未设置默认认证。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				}
			})
		})

		// Collection Shared Headers
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("集合公共请求头 (Collection Headers)").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
			mygoui.Button("+ 添加公共请求头", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				OnClick: w.addCollectionHeaderRowUI,
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(170)).Children(func() {
			w.renderHeadersTable(
				w.colHeadersRowsSig,
				w.commitCollectionSettingsUI,
				w.removeCollectionHeaderRowUI,
				"例如 X-App-Id",
				"例如 fancun 或 {{appId}}",
				"集合公共请求头表",
			)
		})

		ui.Row().Style(s.Gap(8), s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
			mygoui.Button("关闭", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeMiddle,
				OnClick: func() {
					w.colSettingsOpenSig.Set(false)
				},
			})
			mygoui.Button("保存集合配置", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeMiddle,
				Icon:    lucide.Save(),
				OnClick: func() {
					w.commitCollectionSettingsUI()
					if w.saveCollection() {
						w.colSettingsOpenSig.Set(false)
					}
				},
			})
		})
	})
}

func (w *workbench) applyCurlImportUI(asNew bool) {
	raw := strings.TrimSpace(w.curlInputSig.Peek())
	if raw == "" {
		w.curlErrorSig.Set("请先粘贴 cURL 命令")
		return
	}
	parsed, err := apitesting.ParseCurlCommand(raw)
	if err != nil {
		w.curlErrorSig.Set("解析失败：" + err.Error())
		return
	}
	w.importParsedRequestUI(parsed, asNew)
	w.curlErrorSig.Set("")
	w.curlDialogOpenSig.Set(false)
}
