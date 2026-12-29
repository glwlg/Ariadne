# 方寸 Fancun

<p align="center">
  <img src="assets/logo.png" width="96" height="96" alt="方寸 Fancun">
</p>

<p align="center">
  <strong>面向 Windows 的轻量原生效率入口：命令启动器、极速文件检索、截图录屏、开发者工具与独立看图/记事本。</strong>
</p>

<p align="center">
  <a href="https://github.com/glwlg/Ariadne/releases"><img alt="下载" src="https://img.shields.io/badge/Download-Windows%20x64-0f766e"></a>
  <img alt="平台" src="https://img.shields.io/badge/Windows-10%2F11-2563eb">
  <img alt="Go" src="https://img.shields.io/badge/Go-1.27-00add8">
  <img alt="Rust" src="https://img.shields.io/badge/Rust-Native-dea584">
</p>

## 简介

方寸（Fancun）是一个零浏览器内核依赖的 Windows 桌面效率工具。它把应用/文件极速搜索、截图/贴图/录屏、剪贴板历史、记事本、看图、磁盘空间雷达、Hosts 管理、JSON 对比、网络监控、API 调试和 iPhone 投屏统一到轻量快捷键入口，所有核心数据保存在本机。

## 功能亮点

| 模块 | 能力 |
| --- | --- |
| 命令启动器 | `Alt+Q` 呼出，基于 Rust MFT/Trigram 引擎毫秒级检索文件、应用、插件、工具中心与历史记录，支持拼音/分词匹配。 |
| 截图与录屏 | `Alt+A` 区域截图、窗口吸附、标注、自动打码、OCR、二维码识别、原位贴图、区域实时浮窗、滚动长截图与区域录屏。 |
| 剪贴板历史 | 文本与图片监听、搜索、置顶、一键回写、OCR、二维码识别和截图归档。 |
| 记事本 | 轻量多标签编辑器，自动存档未保存草稿、大文件内存映射流畅浏览与选中、Markdown 渲染、JSON 格式化/折叠与多种代码高亮。 |
| 极速看图 | 独立轻量进程 `fancun-viewer.exe`，支持多格式与 WIC 回退解码、底部缩略图导航条、低内存释放与右键/默认打开方式集成。 |
| 磁盘雷达 | Rust NTFS MFT/多线程流式扫描、现代嵌套空间热力图、实时文件变动监听、开发者缓存一键清理与安全回收站删除。 |
| 开发者工具 | Hosts 方案管理、JSON 语义对比、实时网速监控与贴边网速小窗、API 调试（支持 SSE 流式输出）、工作流宏与设置中心。 |
| iPhone 投屏 | 启动器输入 `投屏` 或 `airplay` 打开投屏中心，内置 UxPlay 接收与蓝牙 HID 键鼠直控。 |
| 本地数据 | 运行数据写入 `%APPDATA%\Fancun\fancun.sqlite`，安装目录与用户数据目录分离。 |
| 发布包 | 用户级单文件安装器，支持静默升级、自动保留最近 2 份旧版备份、开始菜单/卸载入口与文件索引后台服务。 |

## 快速安装

1. 打开 [Releases](https://github.com/glwlg/Ariadne/releases)。
2. 下载最新的 `FancunSetup-dev-windows-x64.exe`。
3. 双击安装器，按需选择安装位置、桌面快捷方式与随 Windows 启动；开始菜单入口与卸载入口始终创建。

静默安装和升级同样会创建或修复开始菜单入口。`--no-desktop-shortcut`（或旧参数 `--no-shortcuts`）只跳过桌面快捷方式。

默认安装目录与用户数据目录：

```text
安装目录：%LOCALAPPDATA%\Programs\Fancun
用户数据：%APPDATA%\Fancun
```

卸载时从开始菜单运行 `Uninstall Fancun`。

## 从 Ariadne 迁入

Fancun 安装器与首次启动会自动将旧 `%APPDATA%\Ariadne` 配置、数据库、截图、剪贴板记录及安全凭据复制迁入 Fancun，并保留旧目录及旧凭据，不会覆盖已有独立 Fancun 数据。

## 从源码构建

### 环境要求

- Windows 10/11 x64（或 WSL2 交叉构建）
- Go 1.27+
- Rust stable + `x86_64-pc-windows-msvc` 目标（编译 `fancun_search.dll` 与 `fancun_diskradar.dll`）
- .NET 8 SDK（发布 `Fancun.CaptureHost.exe` 与 `Fancun.iPhoneControl.exe`）

### 测试与打包

```powershell
go test . ./cmd/... ./internal/...
task windows:verify
task windows:package
```

在 WSL2 下交叉构建 Windows 完整安装包：

```bash
./scripts/build-windows-wsl.sh
```

发布产物输出到：

```text
dist/release/FancunSetup-dev-windows-x64.exe
dist/release/SHA256SUMS
```

## 常用任务（Taskfile）

| 命令 | 用途 |
| --- | --- |
| `task windows:build` | 构建 Windows 主程序、看图程序及全部原生组件。 |
| `task native:file-search` | 构建 Rust 文件搜索动态库 `fancun_search.dll`。 |
| `task native:disk-radar` | 构建 Rust 磁盘雷达动态库 `fancun_diskradar.dll`。 |
| `task native:capture-host` | 发布截图与网速小窗原生宿主 `Fancun.CaptureHost.exe`。 |
| `task native:uxplay` | 构建内置 Windows x64 AirPlay 接收运行库。 |
| `task native:iphone-control` | 发布蓝牙 HID iPhone 控制组件。 |
| `task windows:verify` | 运行 Go 与 .NET 回归验证。 |
| `task windows:package` | 生成用户级安装器与 SHA256SUMS 校验文件。 |
| `task windows:search-perf` | 运行搜索 p95 性能基准。 |
| `task windows:perf` | 运行桌面冷启动与热键性能探针。 |
| `task windows:autostart-smoke` | 验证 HKCU Run 自启动注册路径。 |

iPhone 投屏的连接方法、局域网授权与运行库重建说明见 [投屏说明](docs/airplay.md)。

## 项目结构

```text
.
├── assets/                  # 应用图标与品牌资源
├── cmd/                     # 看图入口、打包、性能基准与烟测命令
├── docs/                    # 模块说明与协作文档
├── internal/                # Go 服务、SQLite 存储、平台集成与原生界面
├── native/                  # Rust 搜索/磁盘扫描引擎与 C# WPF 原生宿主
├── scripts/                 # Windows / WSL 构建与验证脚本
├── winres/                  # Windows 图标、manifest 和版本资源
└── Taskfile.yml             # 构建与验收任务入口
```

## 设计原则

- 启动器保持极简轻量，复杂工具在独立窗口中按需打开。
- 搜索结果显式声明可执行动作，不从文件路径隐式推断。
- 本地优先，涉及外发 AI 或高风险系统操作均需明确确认。
- 安装目录与用户数据目录分离，升级与卸载默认保留用户数据。

## 许可证

仓库当前没有声明开源许可证。使用、分发或二次开发前，请先和维护者确认授权边界。
