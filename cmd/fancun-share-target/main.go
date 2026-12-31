package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"fancun/internal/workdocs"
)

func main() {
	storageDirFlag := flag.String("storage-dir", "", "Fancun workdocs storage dir (defaults to %APPDATA%\\Fancun)")
	sourceFlag := flag.String("source", "", "Manual CLI ingest: source app name")
	titleFlag := flag.String("title", "", "Manual CLI ingest: title")
	textFlag := flag.String("text", "", "Manual CLI ingest: text")
	urlFlag := flag.String("url", "", "Manual CLI ingest: URL")
	fileFlag := flag.String("file", "", "Manual CLI ingest: local file path")
	noReveal := flag.Bool("no-reveal", false, "Do not wake fancun.exe after staging")
	flag.Parse()

	inboxDir := workdocs.DefaultShareInboxDir()
	if trimmed := strings.TrimSpace(*storageDirFlag); trimmed != "" {
		inboxDir = filepath.Join(trimmed, "workdocs-share-inbox")
	}

	logger, closeLog := initLogger(filepath.Dir(inboxDir))
	defer closeLog()

	logger.Printf("FancunShareTarget started args=%v inboxDir=%s", os.Args, inboxDir)

	var payload *workdocs.ShareStagePayload
	if *textFlag != "" || *urlFlag != "" || *fileFlag != "" {
		payload = &workdocs.ShareStagePayload{
			SourceApp: strings.TrimSpace(*sourceFlag),
			Title:     strings.TrimSpace(*titleFlag),
			Text:      *textFlag,
			URL:       strings.TrimSpace(*urlFlag),
		}
		if payload.SourceApp == "" {
			payload.SourceApp = "微信"
		}
		if *fileFlag != "" {
			data, err := os.ReadFile(*fileFlag)
			if err != nil {
				logger.Fatalf("read --file failed: %v", err)
			}
			payload.Files = append(payload.Files, workdocs.ShareStageFile{
				Name:       filepath.Base(*fileFlag),
				SourcePath: *fileFlag,
				Data:       data,
			})
		}
	} else {
		captured, isShare, err := captureWindowsShareTarget(logger)
		if err != nil {
			logger.Printf("captureWindowsShareTarget error: %v", err)
			os.Exit(1)
		}
		if !isShare || captured == nil {
			logger.Printf("Not a ShareTarget activation; opening Fancun Work Docs and exiting")
			if !*noReveal {
				revealFancunWorkDocs("", logger)
			}
			return
		}
		payload = captured
		if workdocs.IsWeChatTransferTargetStub(payload.Title, payload.Description, payload.Text, payload.HTML, payload.URL, len(payload.Files)) {
			heal := workdocs.ResetWeChatShareSender()
			payload.SourceApp = "微信"
			payload.WeChatSelfHealed = heal.Attempted
			payload.WeChatHealDetail = heal.Detail
			logger.Printf("Detected WeChat TransferTarget sample stub; self-heal attempted=%v killed=%v detail=%s", heal.Attempted, heal.KilledPIDs, heal.Detail)
		}
	}

	item, err := workdocs.StageSharePayload(inboxDir, *payload)
	if err != nil {
		logger.Printf("StageSharePayload failed: %v", err)
		os.Exit(1)
	}
	logger.Printf("Staged share item id=%s source=%q files=%d textLen=%d", item.ID, item.SourceApp, len(item.Files), len(item.Text))

	if !*noReveal {
		revealFancunWorkDocs(item.ID, logger)
	}
}

func initLogger(baseDir string) (*log.Logger, func()) {
	logDir := filepath.Join(baseDir, "logs")
	_ = os.MkdirAll(logDir, 0o700)
	f, err := os.OpenFile(filepath.Join(logDir, "share-target.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return log.New(os.Stderr, "[fancun-share-target] ", log.LstdFlags), func() {}
	}
	return log.New(f, "[fancun-share-target] ", log.LstdFlags), func() { _ = f.Close() }
}

func formatRevealArgs(batchID string) string {
	if strings.TrimSpace(batchID) == "" {
		return "--view work-docs"
	}
	return fmt.Sprintf("--view work-docs --share-inbox %s", strings.TrimSpace(batchID))
}
