//go:build windows

package workdocsui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
)

var (
	officeCOMCheckOnce sync.Once
	officeCOMAvail     bool
)

func officeCOMSupported() bool {
	officeCOMCheckOnce.Do(func() {
		for _, progID := range []string{`Word.Application\CLSID`, `Excel.Application\CLSID`, `PowerPoint.Application\CLSID`} {
			if _, ok := regReadDefaultString(hkeyClassesRoot, progID); ok {
				officeCOMAvail = true
				return
			}
		}
	})
	return officeCOMAvail
}

// Pure native Windows Script Host (cscript.exe) late-bound IDispatch COM exporter:
// - Boots in ~20ms (no .NET CLR / PowerShell startup delay)
// - Avoids .NET Office PIA [ref] marshaling bugs and STA message-pump deadlocks
// - Receives exact UTF-16 paths via WScript.Arguments (safe for Chinese, spaces, '&', '%')
// - Disables macros (AutomationSecurity = 3), suppresses alerts, and guarantees clean Quit.
const officeCOMExportVBS = `Option Explicit
Dim kind, inPath, outPath
If WScript.Arguments.Count < 3 Then
  WScript.StdErr.WriteLine "Missing arguments"
  WScript.Quit 2
End If
kind = LCase(WScript.Arguments(0))
inPath = WScript.Arguments(1)
outPath = WScript.Arguments(2)

If kind = "word" Then
  ExportWord inPath, outPath
ElseIf kind = "excel" Then
  ExportExcel inPath, outPath
ElseIf kind = "ppt" Then
  ExportPowerPoint inPath, outPath
Else
  WScript.StdErr.WriteLine "Unsupported kind: " & kind
  WScript.Quit 2
End If

Sub ExportWord(src, dst)
  On Error Resume Next
  Dim app, doc, errNum, errDesc
  Set app = CreateObject("Word.Application")
  If Err.Number <> 0 Then
    WScript.StdErr.WriteLine "Word init failed: " & Err.Description
    WScript.Quit 1
  End If
  app.Visible = False
  app.DisplayAlerts = 0
  app.AutomationSecurity = 3
  Err.Clear
  Set doc = app.Documents.Open(src, False, True, False)
  If Err.Number <> 0 Or doc Is Nothing Then
    errNum = Err.Number
    errDesc = Err.Description
    app.Quit 0
    WScript.StdErr.WriteLine "Word open failed (" & errNum & "): " & errDesc
    WScript.Quit 1
  End If
  Err.Clear
  doc.SaveAs2 dst, 17
  If Err.Number <> 0 Then
    Err.Clear
    doc.SaveAs dst, 17
  End If
  errNum = Err.Number
  errDesc = Err.Description
  doc.Close 0
  Set doc = Nothing
  app.Quit 0
  Set app = Nothing
  If errNum <> 0 Then
    WScript.StdErr.WriteLine "Word export failed (" & errNum & "): " & errDesc
    WScript.Quit 1
  End If
End Sub

Sub ExportExcel(src, dst)
  On Error Resume Next
  Dim app, wb, ws, errNum, errDesc
  Set app = CreateObject("Excel.Application")
  If Err.Number <> 0 Then
    WScript.StdErr.WriteLine "Excel init failed: " & Err.Description
    WScript.Quit 1
  End If
  app.Visible = False
  app.DisplayAlerts = False
  app.ScreenUpdating = False
  app.AutomationSecurity = 3
  Err.Clear
  Set wb = app.Workbooks.Open(src, 0, True, , "", "", True)
  If Err.Number <> 0 Or wb Is Nothing Then
    errNum = Err.Number
    errDesc = Err.Description
    app.Quit
    WScript.StdErr.WriteLine "Excel open failed (" & errNum & "): " & errDesc
    WScript.Quit 1
  End If
  For Each ws In wb.Worksheets
    Err.Clear
    ws.PageSetup.Orientation = 2
    ws.PageSetup.Zoom = False
    ws.PageSetup.FitToPagesWide = 1
    ws.PageSetup.FitToPagesTall = False
  Next
  Err.Clear
  wb.ExportAsFixedFormat 0, dst
  errNum = Err.Number
  errDesc = Err.Description
  wb.Close False
  Set wb = Nothing
  app.Quit
  Set app = Nothing
  If errNum <> 0 Then
    WScript.StdErr.WriteLine "Excel export failed (" & errNum & "): " & errDesc
    WScript.Quit 1
  End If
End Sub

Sub ExportPowerPoint(src, dst)
  On Error Resume Next
  Dim app, pres, errNum, errDesc
  Set app = CreateObject("PowerPoint.Application")
  If Err.Number <> 0 Then
    WScript.StdErr.WriteLine "PowerPoint init failed: " & Err.Description
    WScript.Quit 1
  End If
  app.AutomationSecurity = 3
  Err.Clear
  ' Open(FileName, ReadOnly=msoTrue(-1), Untitled=msoFalse(0), WithWindow=msoFalse(0))
  Set pres = app.Presentations.Open(src, -1, 0, 0)
  If Err.Number <> 0 Or pres Is Nothing Then
    errNum = Err.Number
    errDesc = Err.Description
    If app.Presentations.Count = 0 Then app.Quit
    WScript.StdErr.WriteLine "PowerPoint open failed (" & errNum & "): " & errDesc
    WScript.Quit 1
  End If
  Err.Clear
  ' ppSaveAsPDF = 32
  pres.SaveAs dst, 32
  errNum = Err.Number
  errDesc = Err.Description
  pres.Close
  Set pres = Nothing
  If app.Presentations.Count = 0 Then app.Quit
  Set app = Nothing
  If errNum <> 0 Then
    WScript.StdErr.WriteLine "PowerPoint export failed (" & errNum & "): " & errDesc
    WScript.Quit 1
  End If
End Sub
`

func convertOfficeToPDFPlatform(ctx context.Context, kind, srcPath, dstPDFPath string) error {
	stagePath, cleanupStage, err := stageTempOfficeCopy(srcPath)
	if err != nil {
		return fmt.Errorf("准备临时预览副本失败: %w", err)
	}
	defer cleanupStage()

	scriptFile, err := os.CreateTemp("", "fancun-off-*.vbs")
	if err != nil {
		return fmt.Errorf("准备预览脚本失败: %w", err)
	}
	scriptPath := scriptFile.Name()
	defer os.Remove(scriptPath)
	if _, err := scriptFile.WriteString(officeCOMExportVBS); err != nil {
		_ = scriptFile.Close()
		return fmt.Errorf("写入预览脚本失败: %w", err)
	}
	_ = scriptFile.Close()

	cmd := exec.CommandContext(ctx, "cscript.exe",
		"//B",
		"//NoLogo",
		"//T:26",
		scriptPath,
		kind,
		stagePath,
		dstPDFPath,
	)
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("本机 Office 渲染超时，请点击“用桌面 Office 打开”或切换视图")
		}
		detail := strings.TrimSpace(outBuf.String())
		if len(detail) > 220 {
			detail = detail[:220] + "…"
		}
		if detail != "" {
			return fmt.Errorf("本机 Office 渲染失败: %s", detail)
		}
		return fmt.Errorf("本机 Office 渲染失败: %w", err)
	}
	return nil
}

func stageTempOfficeCopy(srcPath string) (string, func(), error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return "", nil, err
	}
	defer in.Close()

	ext := normalizedOfficeExt(srcPath)
	if ext == "" {
		ext = ".tmp"
	}
	tmp, err := os.CreateTemp("", "fancun-off-*"+ext)
	if err != nil {
		return "", nil, err
	}
	tmpPath := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", nil, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", nil, err
	}
	return tmpPath, func() { _ = os.Remove(tmpPath) }, nil
}
