package apitestingui

import (
	"path/filepath"
	"strings"

	"fancun/internal/apitesting"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Stable pointer-keyed row states so ui.Table never recreates a row (or steals
// TextInput focus) when the user edits a cell inside that row.

type paramRowState struct {
	ID      string
	Enabled *ui.Signal[bool]
	Type    *ui.Signal[string]
	Key     *ui.Signal[string]
	Value   *ui.Signal[string]
}

type kvRowState struct {
	ID      string
	Enabled *ui.Signal[bool]
	Key     *ui.Signal[string]
	Value   *ui.Signal[string]
}

type formFieldRowState struct {
	ID      string
	Enabled *ui.Signal[bool]
	Name    *ui.Signal[string]
	Type    *ui.Signal[string]
	Value   *ui.Signal[string]
}

type varRowState struct {
	ID      string
	Enabled *ui.Signal[bool]
	Key     *ui.Signal[string]
	Value   *ui.Signal[string]
	Secret  *ui.Signal[bool]
	Reveal  *ui.Signal[bool]
}

type assertionRowState struct {
	ID       string
	Enabled  *ui.Signal[bool]
	Kind     *ui.Signal[string]
	Target   *ui.Signal[string]
	Operator *ui.Signal[string]
	Expected *ui.Signal[string]
}

type extractRowState struct {
	ID      string
	Enabled *ui.Signal[bool]
	Name    *ui.Signal[string]
	Source  *ui.Signal[string]
	Target  *ui.Signal[string]
	Scope   *ui.Signal[string]
}

func paramsToRowStates(items []apitesting.Param) []*paramRowState {
	rows := make([]*paramRowState, 0, len(items))
	for _, p := range items {
		id := firstNonEmpty(p.ID, newLocalID("prm"))
		typ := p.Type
		if typ != "path" {
			typ = "query"
		}
		rows = append(rows, &paramRowState{
			ID:      id,
			Enabled: ui.NewSignal(p.Enabled),
			Type:    ui.NewSignal(typ),
			Key:     ui.NewSignal(p.Name),
			Value:   ui.NewSignal(p.Value),
		})
	}
	return rows
}

func rowStatesToParams(rows []*paramRowState) []apitesting.Param {
	out := make([]apitesting.Param, 0, len(rows))
	for _, r := range rows {
		typ := r.Type.Peek()
		if typ != "path" {
			typ = "query"
		}
		out = append(out, apitesting.Param{
			ID:      firstNonEmpty(r.ID, newLocalID("prm")),
			Name:    strings.TrimSpace(r.Key.Peek()),
			Value:   r.Value.Peek(),
			Type:    typ,
			Enabled: r.Enabled.Peek(),
		})
	}
	return out
}

func headersToRowStates(items []apitesting.Header) []*kvRowState {
	rows := make([]*kvRowState, 0, len(items))
	for _, h := range items {
		rows = append(rows, &kvRowState{
			ID:      firstNonEmpty(h.ID, newLocalID("hdr")),
			Enabled: ui.NewSignal(h.Enabled),
			Key:     ui.NewSignal(h.Name),
			Value:   ui.NewSignal(h.Value),
		})
	}
	return rows
}

func rowStatesToHeaders(rows []*kvRowState) []apitesting.Header {
	out := make([]apitesting.Header, 0, len(rows))
	for _, r := range rows {
		out = append(out, apitesting.Header{
			ID:      firstNonEmpty(r.ID, newLocalID("hdr")),
			Name:    strings.TrimSpace(r.Key.Peek()),
			Value:   r.Value.Peek(),
			Enabled: r.Enabled.Peek(),
		})
	}
	return out
}

func formFieldsToRowStates(items []apitesting.FormField) []*formFieldRowState {
	rows := make([]*formFieldRowState, 0, len(items))
	for _, f := range items {
		ft := f.Type
		if ft != "file" {
			ft = "text"
		}
		rows = append(rows, &formFieldRowState{
			ID:      firstNonEmpty(f.ID, newLocalID("fld")),
			Enabled: ui.NewSignal(f.Enabled),
			Name:    ui.NewSignal(f.Name),
			Type:    ui.NewSignal(ft),
			Value:   ui.NewSignal(f.Value),
		})
	}
	return rows
}

func rowStatesToFormFields(rows []*formFieldRowState) []apitesting.FormField {
	out := make([]apitesting.FormField, 0, len(rows))
	for _, r := range rows {
		ft := r.Type.Peek()
		if ft != "file" {
			ft = "text"
		}
		out = append(out, apitesting.FormField{
			ID:      firstNonEmpty(r.ID, newLocalID("fld")),
			Name:    strings.TrimSpace(r.Name.Peek()),
			Value:   r.Value.Peek(),
			Type:    ft,
			Enabled: r.Enabled.Peek(),
		})
	}
	return out
}

func variablesToRowStates(items []apitesting.Variable) []*varRowState {
	rows := make([]*varRowState, 0, len(items))
	for _, v := range items {
		rows = append(rows, &varRowState{
			ID:      firstNonEmpty(v.ID, newLocalID("var")),
			Enabled: ui.NewSignal(v.Enabled),
			Key:     ui.NewSignal(v.Name),
			Value:   ui.NewSignal(v.Value),
			Secret:  ui.NewSignal(v.Secret),
			Reveal:  ui.NewSignal(false),
		})
	}
	return rows
}

func rowStatesToVariables(rows []*varRowState) []apitesting.Variable {
	out := make([]apitesting.Variable, 0, len(rows))
	for _, r := range rows {
		out = append(out, apitesting.Variable{
			ID:      firstNonEmpty(r.ID, newLocalID("var")),
			Name:    strings.TrimSpace(r.Key.Peek()),
			Value:   r.Value.Peek(),
			Enabled: r.Enabled.Peek(),
			Secret:  r.Secret.Peek(),
		})
	}
	return out
}

func assertionsToRowStates(items []apitesting.Assertion) []*assertionRowState {
	rows := make([]*assertionRowState, 0, len(items))
	for _, a := range items {
		rows = append(rows, &assertionRowState{
			ID:       firstNonEmpty(a.ID, newLocalID("ast")),
			Enabled:  ui.NewSignal(a.Enabled),
			Kind:     ui.NewSignal(firstNonEmpty(a.Kind, "status")),
			Target:   ui.NewSignal(a.Target),
			Operator: ui.NewSignal(firstNonEmpty(a.Operator, "equals")),
			Expected: ui.NewSignal(a.Expected),
		})
	}
	return rows
}

func rowStatesToAssertions(rows []*assertionRowState) []apitesting.Assertion {
	out := make([]apitesting.Assertion, 0, len(rows))
	for _, r := range rows {
		out = append(out, apitesting.Assertion{
			ID:       firstNonEmpty(r.ID, newLocalID("ast")),
			Kind:     firstNonEmpty(r.Kind.Peek(), "status"),
			Target:   strings.TrimSpace(r.Target.Peek()),
			Operator: firstNonEmpty(r.Operator.Peek(), "equals"),
			Expected: r.Expected.Peek(),
			Enabled:  r.Enabled.Peek(),
		})
	}
	return out
}

func extractsToRowStates(items []apitesting.VarExtract) []*extractRowState {
	rows := make([]*extractRowState, 0, len(items))
	for _, e := range items {
		rows = append(rows, &extractRowState{
			ID:      firstNonEmpty(e.ID, newLocalID("ext")),
			Enabled: ui.NewSignal(e.Enabled),
			Name:    ui.NewSignal(e.Name),
			Source:  ui.NewSignal(firstNonEmpty(e.Source, "json")),
			Target:  ui.NewSignal(e.Target),
			Scope:   ui.NewSignal(firstNonEmpty(e.Scope, "environment")),
		})
	}
	return rows
}

func rowStatesToExtracts(rows []*extractRowState) []apitesting.VarExtract {
	out := make([]apitesting.VarExtract, 0, len(rows))
	for _, r := range rows {
		out = append(out, apitesting.VarExtract{
			ID:      firstNonEmpty(r.ID, newLocalID("ext")),
			Name:    strings.TrimSpace(r.Name.Peek()),
			Source:  firstNonEmpty(r.Source.Peek(), "json"),
			Target:  strings.TrimSpace(r.Target.Peek()),
			Scope:   firstNonEmpty(r.Scope.Peek(), "environment"),
			Enabled: r.Enabled.Peek(),
		})
	}
	return out
}

func (w *workbench) renderParamsTable() {
	cols := []ui.TableColumn{
		{ID: "en", Title: "启用", Width: 44, Fixed: true, Align: s.Center},
		{ID: "type", Title: "类型", Width: 86, Fixed: true},
		{ID: "key", Title: "参数名 (Key)", MinWidth: 110},
		{ID: "val", Title: "参数值 (Value)", MinWidth: 130},
		{ID: "act", Title: "", Width: 36, Fixed: true, Align: s.Center},
	}
	ui.Table(w.paramsRowsSig, func(r *paramRowState) string { return r.ID }, cols, func(r *paramRowState, col int) {
		switch col {
		case 0:
			ui.Checkbox(r.Enabled, "").Label("启用参数").OnChange(w.commitParamRowsUI)
		case 1:
			ui.SelectNamed(r.Type, paramTypeValues, paramTypeLabel).
				Label("参数类型").
				OnChange(w.commitParamRowsUI).
				Style(s.Width(s.Fill), s.FontSize(12))
		case 2:
			ui.TextInput(r.Key).
				Placeholder("例如 page 或 id").
				OnChange(w.commitParamRowsUI).
				Label("参数名").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 3:
			ui.TextInput(r.Value).
				Placeholder("例如 1 或 {{id}}").
				OnChange(w.commitParamRowsUI).
				Label("参数值").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 4:
			mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
				Size:   mygoui.SizeSmall,
				Danger: true,
				Title:  "删除参数",
				OnClick: func() {
					w.removeParamRowUI(r.ID)
				},
			})
		}
	}).RowHeight(36).Label("请求参数表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(120))
}

func (w *workbench) renderHeadersTable(rowsSig *ui.Signal[[]*kvRowState], onCommit func(), onRemove func(string), keyPlaceholder, valPlaceholder, tableLabel string) {
	cols := []ui.TableColumn{
		{ID: "en", Title: "启用", Width: 44, Fixed: true, Align: s.Center},
		{ID: "key", Title: "请求头名称 (Key)", MinWidth: 130},
		{ID: "val", Title: "值 (Value)", MinWidth: 150},
		{ID: "act", Title: "", Width: 36, Fixed: true, Align: s.Center},
	}
	ui.Table(rowsSig, func(r *kvRowState) string { return r.ID }, cols, func(r *kvRowState, col int) {
		switch col {
		case 0:
			ui.Checkbox(r.Enabled, "").Label("启用请求头").OnChange(onCommit)
		case 1:
			ui.TextInput(r.Key).
				Placeholder(keyPlaceholder).
				OnChange(onCommit).
				Label("请求头名称").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 2:
			ui.TextInput(r.Value).
				Placeholder(valPlaceholder).
				OnChange(onCommit).
				Label("请求头值").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 3:
			mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
				Size:   mygoui.SizeSmall,
				Danger: true,
				Title:  "删除请求头",
				OnClick: func() {
					onRemove(r.ID)
				},
			})
		}
	}).RowHeight(36).Label(tableLabel).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(120))
}

func (w *workbench) renderFormFieldsTable(multipartMode bool) {
	var cols []ui.TableColumn
	if multipartMode {
		cols = []ui.TableColumn{
			{ID: "en", Title: "启用", Width: 44, Fixed: true, Align: s.Center},
			{ID: "name", Title: "字段名 (Name)", MinWidth: 110},
			{ID: "type", Title: "类型", Width: 84, Fixed: true},
			{ID: "val", Title: "值 / 文件路径", MinWidth: 170},
			{ID: "act", Title: "", Width: 36, Fixed: true, Align: s.Center},
		}
	} else {
		cols = []ui.TableColumn{
			{ID: "en", Title: "启用", Width: 44, Fixed: true, Align: s.Center},
			{ID: "name", Title: "字段名 (Name)", MinWidth: 130},
			{ID: "val", Title: "字段值 (Value)", MinWidth: 170},
			{ID: "act", Title: "", Width: 36, Fixed: true, Align: s.Center},
		}
	}

	ui.Table(w.formFieldsRowsSig, func(r *formFieldRowState) string { return r.ID }, cols, func(r *formFieldRowState, col int) {
		if !multipartMode {
			switch col {
			case 0:
				ui.Checkbox(r.Enabled, "").Label("启用表单字段").OnChange(w.commitFormFieldsUI)
			case 1:
				ui.TextInput(r.Name).
					Placeholder("例如 grant_type").
					OnChange(w.commitFormFieldsUI).
					Label("表单字段名").
					Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
			case 2:
				ui.TextInput(r.Value).
					Placeholder("例如 client_credentials 或 {{var}}").
					OnChange(w.commitFormFieldsUI).
					Label("表单字段值").
					Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
			case 3:
				mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
					Size:   mygoui.SizeSmall,
					Danger: true,
					Title:  "删除字段",
					OnClick: func() {
						w.removeFormFieldRowUI(r.ID)
					},
				})
			}
			return
		}

		switch col {
		case 0:
			ui.Checkbox(r.Enabled, "").Label("启用表单字段").OnChange(w.commitFormFieldsUI)
		case 1:
			ui.TextInput(r.Name).
				Placeholder("字段名").
				OnChange(w.commitFormFieldsUI).
				Label("Multipart 字段名").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 2:
			ui.SelectNamed(r.Type, formFieldTypeValues, formFieldTypeLabel).
				Label("字段类型").
				OnChange(w.commitFormFieldsUI).
				Style(s.Width(s.Fill), s.FontSize(12))
		case 3:
			isFileMemo := ui.NewMemo(func() bool { return r.Type.Get() == "file" })
			ui.Show(isFileMemo, func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
					ui.TextInput(r.Value).
						Placeholder("选择待上传文件...").
						OnChange(w.commitFormFieldsUI).
						Label("上传文件路径").
						Style(s.Grow(1), s.MinWidth(0), s.Font(mygoui.MonoFont), s.FontSize(12))
					mygoui.Button("选择文件", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						Icon:    lucide.Paperclip(),
						OnClick: func() {
							w.pickMultipartFile(r)
						},
					})
				})
			}, func() {
				ui.TextInput(r.Value).
					Placeholder("文本值或 {{变量}}").
					OnChange(w.commitFormFieldsUI).
					Label("Multipart 文本值").
					Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
			})
		case 4:
			mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
				Size:   mygoui.SizeSmall,
				Danger: true,
				Title:  "删除字段",
				OnClick: func() {
					w.removeFormFieldRowUI(r.ID)
				},
			})
		}
	}).RowHeight(36).Label("表单字段表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(140))
}

func (w *workbench) pickMultipartFile(row *formFieldRowState) {
	win := w.window()
	curPath := strings.TrimSpace(row.Value.Peek())
	defaultDir := ""
	if curPath != "" {
		defaultDir = filepath.Dir(curPath)
	}
	go func() {
		paths, err := w.pickOpenFile(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       "选择上传文件",
			DefaultPath: defaultDir,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		picked := paths[0]
		w.postUI(func() {
			row.Type.Set("file")
			row.Value.Set(picked)
			w.commitFormFieldsUI()
		})
	}()
}

func (w *workbench) renderVariablesTable(rowsSig *ui.Signal[[]*varRowState], onCommit func(), onRemove func(string), keyPlaceholder, valPlaceholder, tableLabel string) {
	cols := []ui.TableColumn{
		{ID: "en", Title: "启用", Width: 44, Fixed: true, Align: s.Center},
		{ID: "key", Title: "变量名", MinWidth: 110},
		{ID: "val", Title: "变量值", MinWidth: 150},
		{ID: "sec", Title: "密钥", Width: 68, Fixed: true, Align: s.Center},
		{ID: "act", Title: "", Width: 36, Fixed: true, Align: s.Center},
	}
	ui.Table(rowsSig, func(r *varRowState) string { return r.ID }, cols, func(r *varRowState, col int) {
		switch col {
		case 0:
			ui.Checkbox(r.Enabled, "").Label("启用变量").OnChange(onCommit)
		case 1:
			ui.TextInput(r.Key).
				Placeholder(keyPlaceholder).
				OnChange(onCommit).
				Label("变量名").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 2:
			maskedMemo := ui.NewMemo(func() bool {
				return r.Secret.Get() && !r.Reveal.Get()
			})
			ui.TextInput(r.Value).
				Placeholder(valPlaceholder).
				Password(maskedMemo).
				OnChange(onCommit).
				Label("变量值").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 3:
			ui.Row().Style(s.Gap(2), s.Align(s.Center)).Children(func() {
				ui.Checkbox(r.Secret, "").Label("标记为密钥").Tooltip("标记为密钥后 Git 同步自动脱敏").OnChange(onCommit)
				ui.Show(r.Secret, func() {
					ui.Show(r.Reveal, func() {
						mygoui.ActionIcon(lucide.EyeOff(), mygoui.ActionIconProps{
							Size:  mygoui.SizeSmall,
							Title: "隐藏密钥值",
							OnClick: func() {
								r.Reveal.Set(false)
							},
						})
					}, func() {
						mygoui.ActionIcon(lucide.Eye(), mygoui.ActionIconProps{
							Size:  mygoui.SizeSmall,
							Title: "显示密钥值",
							OnClick: func() {
								r.Reveal.Set(true)
							},
						})
					})
				})
			})
		case 4:
			mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
				Size:   mygoui.SizeSmall,
				Danger: true,
				Title:  "删除变量",
				OnClick: func() {
					onRemove(r.ID)
				},
			})
		}
	}).RowHeight(36).Label(tableLabel).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(110))
}

func (w *workbench) renderAssertionsTable() {
	cols := []ui.TableColumn{
		{ID: "en", Title: "启用", Width: 42, Fixed: true, Align: s.Center},
		{ID: "kind", Title: "类型", Width: 96, Fixed: true},
		{ID: "target", Title: "路径 / 头名", MinWidth: 100},
		{ID: "op", Title: "条件", Width: 92, Fixed: true},
		{ID: "exp", Title: "期望值", MinWidth: 90},
		{ID: "act", Title: "", Width: 34, Fixed: true, Align: s.Center},
	}
	ui.Table(w.assertionsRowsSig, func(r *assertionRowState) string { return r.ID }, cols, func(r *assertionRowState, col int) {
		switch col {
		case 0:
			ui.Checkbox(r.Enabled, "").Label("启用断言").OnChange(w.commitAssertionsUI)
		case 1:
			ui.SelectNamed(r.Kind, assertionKindValues, assertionKindLabel).
				Label("断言类型").
				OnChange(w.commitAssertionsUI).
				Style(s.Width(s.Fill), s.FontSize(12))
		case 2:
			ui.TextInput(r.Target).
				Placeholder("$.data.id / Header").
				OnChange(w.commitAssertionsUI).
				Label("断言目标").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 3:
			ui.SelectNamed(r.Operator, assertionOpValues, assertionOpLabel).
				Label("断言操作符").
				OnChange(w.commitAssertionsUI).
				Style(s.Width(s.Fill), s.FontSize(12))
		case 4:
			ui.TextInput(r.Expected).
				Placeholder("期望值").
				OnChange(w.commitAssertionsUI).
				Label("期望值").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 5:
			mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
				Size:   mygoui.SizeSmall,
				Danger: true,
				Title:  "删除断言",
				OnClick: func() {
					w.removeAssertionRowUI(r.ID)
				},
			})
		}
	}).RowHeight(36).Label("断言规则表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(110))
}

func (w *workbench) renderVarExtractsTable() {
	cols := []ui.TableColumn{
		{ID: "en", Title: "启用", Width: 42, Fixed: true, Align: s.Center},
		{ID: "name", Title: "变量名", MinWidth: 90},
		{ID: "src", Title: "来源", Width: 82, Fixed: true},
		{ID: "target", Title: "路径 / 头名", MinWidth: 110},
		{ID: "scope", Title: "作用域", Width: 76, Fixed: true},
		{ID: "act", Title: "", Width: 34, Fixed: true, Align: s.Center},
	}
	ui.Table(w.extractsRowsSig, func(r *extractRowState) string { return r.ID }, cols, func(r *extractRowState, col int) {
		switch col {
		case 0:
			ui.Checkbox(r.Enabled, "").Label("启用提取").OnChange(w.commitExtractsUI)
		case 1:
			ui.TextInput(r.Name).
				Placeholder("例如 token").
				OnChange(w.commitExtractsUI).
				Label("提取变量名").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 2:
			ui.SelectNamed(r.Source, varExtractSourceValues, varExtractSourceLabel).
				Label("提取来源").
				OnChange(w.commitExtractsUI).
				Style(s.Width(s.Fill), s.FontSize(12))
		case 3:
			ui.TextInput(r.Target).
				Placeholder("$.data.token").
				OnChange(w.commitExtractsUI).
				Label("提取路径").
				Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))
		case 4:
			ui.SelectNamed(r.Scope, varExtractScopeValues, varExtractScopeLabel).
				Label("提取作用域").
				OnChange(w.commitExtractsUI).
				Style(s.Width(s.Fill), s.FontSize(12))
		case 5:
			mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
				Size:   mygoui.SizeSmall,
				Danger: true,
				Title:  "删除提取规则",
				OnClick: func() {
					w.removeExtractRowUI(r.ID)
				},
			})
		}
	}).RowHeight(36).Label("响应变量提取表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(110))
}
