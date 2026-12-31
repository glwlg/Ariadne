package apitestingui

import (
	"fmt"
	"strings"
	"time"

	"fancun/internal/apitesting"
	"fancun/internal/mygoui"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

type kvTableSpec struct {
	KeyHeader        string
	ValueHeader      string
	KeyPlaceholder   string
	ValuePlaceholder string
	EmptyText        string
	RowPrefix        string
	Disabled         bool
}

func (w *workbench) renderKVTable(c *ui.Context, tk *theme.Tokens, rows *[]kvRow, spec kvTableSpec) bool {
	changed := false
	deleteIdx := -1

	ui.Column(c).
		Radius(tk.BorderRadius).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Clip().
		Children(func() {
			// Table header
			ui.Row(c).
				Padding(7, 8).
				Gap(6).
				AlignItems(ui.Center).
				Background(tk.FillQuaternary).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					ui.Box(c).Width(24).Shrink(0)
					ui.Text(c, spec.KeyHeader).FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).Grow(2).Basis(0).MinWidth(0).SingleLine()
					ui.Text(c, spec.ValueHeader).FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).Grow(3).Basis(0).MinWidth(0).SingleLine()
					ui.Box(c).Width(26).Shrink(0)
				})

			if len(*rows) == 0 {
				mygoui.DividerH(c)
				ui.Row(c).Padding(14, 12).Justify(ui.Center).AlignSelf(ui.Stretch).Children(func() {
					ui.Text(c, spec.EmptyText).FontSize(12).TextColor(tk.TextTertiary)
				})
				return
			}

			for i := range *rows {
				mygoui.DividerH(c)
				r := &(*rows)[i]
				if r.ID == "" {
					r.ID = newLocalID(spec.RowPrefix)
				}
				rc := c.Key(r.ID)
				rowBg := ui.Transparent
				if !r.Enabled {
					rowBg = tk.FillQuaternary
				}
				ui.Row(rc).
					Padding(5, 8).
					Gap(6).
					AlignItems(ui.Center).
					Background(rowBg).
					AlignSelf(ui.Stretch).
					Shrink(0).
					Children(func() {
						ui.Box(rc).Width(24).Center().Shrink(0).Children(func() {
							prevEnabled := r.Enabled
							choice.Checkbox(rc.Key("en"), &r.Enabled, "", choice.CheckboxProps{Size: 15}).
								Disabled(spec.Disabled).
								Label(fmt.Sprintf("%s 第 %d 行启用", spec.KeyHeader, i+1))
							if r.Enabled != prevEnabled {
								changed = true
							}
						})

						ui.Column(rc).Grow(2).Basis(0).MinWidth(0).Children(func() {
							prevKey := r.Key
							field.Input(rc.Key("k"), &r.Key, field.InputProps{
								Placeholder: spec.KeyPlaceholder,
								Size:        theme.Small,
								Variant:     field.InputBorderless,
							}).Font(mygoui.MonoFont).FontSize(12).Disabled(spec.Disabled).Label(fmt.Sprintf("%s 第 %d 行", spec.KeyHeader, i+1))
							if r.Key != prevKey {
								changed = true
							}
						})

						ui.Column(rc).Grow(3).Basis(0).MinWidth(0).Children(func() {
							prevVal := r.Value
							field.Input(rc.Key("v"), &r.Value, field.InputProps{
								Placeholder: spec.ValuePlaceholder,
								Size:        theme.Small,
								Variant:     field.InputBorderless,
							}).Font(mygoui.MonoFont).FontSize(12).Disabled(spec.Disabled).Label(fmt.Sprintf("%s 第 %d 行", spec.ValueHeader, i+1))
							if r.Value != prevVal {
								changed = true
							}
						})

						if action.ActionIcon(rc.Key("del"), lucide.Trash2(), action.ActionIconProps{
							Size:   theme.Small,
							Danger: true,
							Title:  "删除行",
						}).Disabled(spec.Disabled).Shrink(0).Clicked() {
							deleteIdx = i
						}
					})
			}
		})

	if deleteIdx >= 0 && deleteIdx < len(*rows) {
		*rows = append((*rows)[:deleteIdx], (*rows)[deleteIdx+1:]...)
		changed = true
	}
	return changed
}

func paramsToKVRows(items []apitesting.Param) []kvRow {
	rows := make([]kvRow, 0, len(items))
	for _, p := range items {
		id := p.ID
		if id == "" {
			id = newLocalID("prm")
		}
		typ := p.Type
		if typ == "" {
			typ = "query"
		}
		rows = append(rows, kvRow{
			ID:      id,
			Enabled: p.Enabled,
			Key:     p.Name,
			Value:   p.Value,
			Type:    typ,
		})
	}
	return rows
}

func kvRowsToParams(rows []kvRow) []apitesting.Param {
	out := make([]apitesting.Param, 0, len(rows))
	for _, r := range rows {
		id := r.ID
		if id == "" {
			id = newLocalID("prm")
		}
		typ := r.Type
		if typ == "" {
			typ = "query"
		}
		out = append(out, apitesting.Param{
			ID:      id,
			Name:    strings.TrimSpace(r.Key),
			Value:   r.Value,
			Type:    typ,
			Enabled: r.Enabled,
		})
	}
	return out
}

func headersToKVRows(items []apitesting.Header) []kvRow {
	rows := make([]kvRow, 0, len(items))
	for _, h := range items {
		id := h.ID
		if id == "" {
			id = newLocalID("hdr")
		}
		rows = append(rows, kvRow{
			ID:      id,
			Enabled: h.Enabled,
			Key:     h.Name,
			Value:   h.Value,
		})
	}
	return rows
}

func kvRowsToHeaders(rows []kvRow) []apitesting.Header {
	out := make([]apitesting.Header, 0, len(rows))
	for _, r := range rows {
		id := r.ID
		if id == "" {
			id = newLocalID("hdr")
		}
		out = append(out, apitesting.Header{
			ID:      id,
			Name:    strings.TrimSpace(r.Key),
			Value:   r.Value,
			Enabled: r.Enabled,
		})
	}
	return out
}

func variablesToKVRows(items []apitesting.Variable) []kvRow {
	rows := make([]kvRow, 0, len(items))
	for _, v := range items {
		id := v.ID
		if id == "" {
			id = newLocalID("var")
		}
		rows = append(rows, kvRow{
			ID:      id,
			Enabled: v.Enabled,
			Key:     v.Name,
			Value:   v.Value,
			Secret:  v.Secret,
		})
	}
	return rows
}

func kvRowsToVariables(rows []kvRow) []apitesting.Variable {
	out := make([]apitesting.Variable, 0, len(rows))
	for _, r := range rows {
		id := r.ID
		if id == "" {
			id = newLocalID("var")
		}
		out = append(out, apitesting.Variable{
			ID:      id,
			Name:    strings.TrimSpace(r.Key),
			Value:   r.Value,
			Enabled: r.Enabled,
			Secret:  r.Secret,
		})
	}
	return out
}

func countEnabledKV(rows []kvRow) int {
	n := 0
	for _, r := range rows {
		if r.Enabled && strings.TrimSpace(r.Key) != "" {
			n++
		}
	}
	return n
}

func (w *workbench) commitParamRows() {
	params := kvRowsToParams(w.uiParamRows)
	w.uiParamsText = FormatParamsText(params)
	w.mutateActiveRequest(func(req *apitesting.Request) {
		req.Params = params
	}, false)
}

func (w *workbench) commitHeaderRows() {
	headers := kvRowsToHeaders(w.uiHeaderRows)
	w.uiHeadersText = FormatHeadersText(headers)
	w.mutateActiveRequest(func(req *apitesting.Request) {
		req.Headers = headers
	}, false)
}

func (w *workbench) commitEnvVarRows() {
	vars := kvRowsToVariables(w.uiEnvVarRows)
	w.uiEnvVarsText = FormatVariablesText(vars)
	w.mu.Lock()
	if w.draft != nil {
		for i := range w.draft.Environments {
			if w.draft.Environments[i].ID == w.activeEnv {
				w.draft.Environments[i].Variables = vars
				w.draft.Environments[i].UpdatedAt = time.Now().Unix()
				w.dirty = true
				break
			}
		}
	}
	w.mu.Unlock()
}

func (w *workbench) commitColVarRows() {
	vars := kvRowsToVariables(w.uiColVarRows)
	w.uiColVarsText = FormatVariablesText(vars)
	w.mu.Lock()
	if w.draft != nil {
		w.draft.Variables = vars
		w.dirty = true
	}
	w.mu.Unlock()
}
