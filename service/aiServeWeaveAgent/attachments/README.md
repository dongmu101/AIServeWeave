# Agent 文档与视频附件

[Claude Code Agent API 版](../cliagent/CLAUDE_AGENT.md#图片与文档) 与订阅版共享文档转换器和转换名额。API 版在 Chat、Responses 和默认 DeepSeek 的原生 Messages 上支持内联文件，不接入视频转换。下文说明订阅版 `kind: claude` 的 `/v1/messages` 路径。

本模块的转换用于未带 `safeguards` 的请求：兼容桥接路径如下文所述转换全部附件；原生直通只转换视频与 PDF 以外的 base64 文档，结果作为原生内容块交给上游，原生 PDF、`text` 来源文档与图片原样发送（见 [原生直通](../claudecode/README.md#未带-safeguards-的原生直通)）。带安全上下文的请求保留原始结构，不运行本地附件转换；原生图片、PDF、文本等由上游校验，Office 与本平台 `video` 扩展不在该路径自动转换。需要时调用方应在生成安全上下文之前准备原生内容，不能改写安全上下文已经描述的历史。见 [Claude 原生路径说明](../claudecode/README.md#claude-code-auto-服务端安全检查)。

## 请求格式

文件使用 `document` 块，视频使用本平台扩展 `video`；后者不是 Anthropic 原生协议，也不代表原版 Claude Code 客户端有视频上传入口。下列内容块可放入 user 的 `content` 或 `tool_result.content`。

```json
{"type":"document","title":"report.pdf","source":{"type":"base64","media_type":"application/pdf","data":"<PDF base64>"}}
```

```json
{"type":"document","title":"notes.md","source":{"type":"text","media_type":"text/plain","data":"文件内容"}}
```

```json
{"type":"video","title":"demo.mp4","source":{"type":"base64","media_type":"video/mp4","data":"<video base64>"}}
```

例如 Messages 请求为 `{"model":"claude-opus-5-5","max_tokens":2048,"messages":[{"role":"user","content":[{"type":"text","text":"总结附件"}, <上述内容块>]}]}`，将占位内容替换成完整块后再作为 JSON 发送。独立音频、URL、客户端文件路径、`file_id`、`/v1/files` 不在本次范围。

| 文件 | MIME / 编码 |
| --- | --- |
| 文本、代码、CSV、Markdown | UTF-8，`text/*`，或上面的 `source.type: text` |
| JSON、XML、JavaScript | `application/json`、`application/xml`、`application/javascript`，UTF-8 |
| PDF | `application/pdf`，base64 |
| DOC / DOCX | `application/msword` / `application/vnd.openxmlformats-officedocument.wordprocessingml.document` |
| XLS / XLSX | `application/vnd.ms-excel` / `application/vnd.openxmlformats-officedocument.spreadsheetml.sheet` |
| PPT / PPTX | `application/vnd.ms-powerpoint` / `application/vnd.openxmlformats-officedocument.presentationml.presentation` |
| MP4 / MOV / WebM | `video/mp4` / `video/quicktime` / `video/webm`，base64 |

## 内置文档解析

默认随 Agent 二进制提供。无需安装 Poppler、LibreOffice 或单独的 WebAssembly 运行时。路径留空即可启用。内置转换只读取请求提供的字节，不下载远程资源，也不执行文档宏。文档内容会随推理请求发送给配置的上游。

| 格式 | 交给模型的内容 |
| --- | --- |
| PDF | 需要转换时，内嵌 PDFium 提取文字并按页输出最长边 1280 像素的 JPEG。扫描件可通过页图交给视觉模型，Agent 没有本地 OCR。允许原生 PDF 的订阅路径仍保留原件 |
| DOCX | 正文、段落、表格文字及正文引用的受支持图片 |
| PPTX | 按演示文稿指定顺序读取幻灯片文字和引用的图片 |
| XLSX | 可见工作表名和以制表符分隔的单元格值，保留空列，不执行公式 |
| 旧版 DOC、XLS、PPT | 兼容常见 Word 97–2003 正文、Excel BIFF8 数据单元格和 PowerPoint 文本记录。旧编码、修订记录、快速保存、嵌入对象和图表可能影响结果 |

DOCX 和 PPTX 支持内嵌 PNG、JPEG、GIF、WebP。内置 Office 解析以内容为主，对复杂排版、公式、图表、批注和演讲者备注不保证完整重现。加密文件需先解密。需要渲染 Office 的打印版式时可显式配置 `libreoffice_path`。Agent 将用该程序生成 PDF，再按当前请求处理 PDF。保留已配置的外部程序路径时，请确保它们仍有效。

视频约每 5 秒采样一帧，达到帧数上限时按全时长均匀采样；图片最长边 1280，文本标明总时长、采样数量和近似时间点。这是采样分析，不能保证发现帧间短暂事件。有音轨时转为单声道 16 kHz PCM WAV，交给本地 whisper.cpp 输出带时间戳的 SRT 文本；不向外部语音服务上传音轨。无音轨明确标记；空转录表示未识别到语音；识别失败或缺依赖时整个附件明确失败。

## Agent 本地配置

只使用内置文档解析时可以省略整个 `attachments` 配置段。以下列出完整可选配置，程序路径为 Unix 示例。只填写实际使用且存在的程序绝对路径。Windows 使用实际 `.exe` 与模型路径，可含空格。修改后重启 Agent。设置页面保存其他配置时保留此段。

```yaml
attachments:
  # libreoffice_path: /usr/bin/libreoffice
  # pdfinfo_path: /usr/bin/pdfinfo
  # pdftoppm_path: /usr/bin/pdftoppm
  # pdftotext_path: /usr/bin/pdftotext
  ffmpeg_path: /usr/bin/ffmpeg
  ffprobe_path: /usr/bin/ffprobe
  whisper_path: /opt/whisper.cpp/build/bin/whisper-cli
  whisper_model_path: /opt/whisper.cpp/models/ggml-small.bin
  max_file_bytes: 20971520
  max_document_pages: 30
  max_video_seconds: 300
  max_video_frames: 24
  max_concurrent: 1
  timeout: 180s
```

| 场景 | 本地依赖 |
| --- | --- |
| 文本、首轮/历史中的原生 PDF | 无 |
| PDF 提取、渲染 | 默认内置。选择 Poppler 时需同时配置 `pdftoppm_path` 和 `pdftotext_path` |
| Office | 默认内置。可选 LibreOffice。转换为原生 PDF 时，可指定 `pdfinfo_path` 检查页数，留空使用内嵌 PDFium |
| 无音轨视频 | FFprobe、FFmpeg |
| 有音轨视频 | FFprobe、FFmpeg、whisper.cpp 的 `whisper-cli` 和本地多语言模型 |

程序和模型只从本地配置读取，不接受请求或 Gateway 下发的命令、参数模板、模型地址。不自动安装程序、下载模型或改变 PATH。依赖必须准备在实际承载 Claude 的 Agent 上，安装在 Gateway 主机无效。各平台入口和版本需实机验收，尤其 LibreOffice 发行版启动器及 Windows `.exe`。

## 限额与生命周期

- 默认单附件解码后最多 20 MiB；原始 Messages（含 base64 和历史）及转换后的 CLI 输入分别受 32 MiB 上限约束。单附件满足限制不等于整个请求一定通过。
- `max_document_pages` 默认 30。内置转换对 PDF 计实际页数，对演示文稿计幻灯片，对工作簿计工作表，对 Word 使用文档中的分页标记估算。Word 标记不一定等于打印页数。内嵌图片数也受该上限约束。原生直传的 PDF 由上游校验。
- 内置 Office 的 ZIP 包最多 4096 项，解压总量上限 64 MiB。内置 PDF 和 Office 提取的文本最多 4 MiB。PDFium 每次使用独立 WebAssembly 实例，线性内存上限 256 MiB，不挂载宿主文件系统。
- 视频最多 300 秒、24 帧，单次转换超时 180 秒。可配置上限：文件 32 MiB、文档 100 页、视频 3600 秒／100 帧、转换并发 32、超时 1 小时；整份输入限制始终生效。
- 转换共享 Agent 级名额，默认并发 1、不排队；忙时返回 `backpressure`。文本和无需转换的 PDF 不占名额。
- 调用外部程序时每次转换使用独立临时目录，完成、失败、取消均清理；复用既有进程组／Windows Job 回收。输出读取有硬字节上限，拒绝符号链接输出。目录最多 512 个文件、128 MiB，每 25 毫秒监测并在退出后复查；这是监测限制，不是操作系统磁盘配额。
- LibreOffice 使用独立配置，提高宏安全级别并关闭文档链接更新；不执行调用方代码。FFmpeg 仅启用本地 `file,pipe` 协议，并强制 MOV/Matroska 解复用器，拒绝将播放列表当视频读取。
- 转换结果在同一 Claude 运行时的各回合与会话之间共享，按内容和调用方租户区分，不跨租户共享（命中比转换快，这一时间差不能透露其他租户转换过什么）。共享前，原生路径每轮都是独立会话，历史中的文档与视频每轮都要重新转换；兼容桥接重建或恢复会话时也会重新转换整段历史。缓存总量 64 MiB，按最近最少使用淘汰；单个结果超过总量时照常返回，只是不保留；失败结果不保留。同一附件的并发请求只转换一次；发起转换的请求被取消时，等待者用自己的 context 重新转换，其他失败（包括转换超时）直接共享给等待者，不重复转换。续接鉴权比较原始附件和标题，不使用有损转换结果。存活会话的工具结果在续接准入时转换，失败时以「未应用」拒绝，会话保留。

错误分类：缺依赖 `capability_unsupported`；输入无效 `invalid_config`；超限 `response_too_large`；转换失败 `upstream_error`；超时 `timeout`；名额已满 `backpressure`。公开错误沿用 Gateway 通用文本。Agent 的 `Claude attachment processing failed` 日志仅含 `runtime_id` 和固定 `reason`，不记录原件内容、文件名、进程原始诊断或模型路径。

## 验证

默认测试覆盖内置 PDF 文字与页图、Word 与 PowerPoint 文字和图片、Excel 数据、旧版 Office 记录、模拟转换子进程、错误及资源边界、取消和清理、设置页保留配置，以及跨两个 Gateway、真实 mTLS 的 JSON/SSE、PDF/Office/视频工具续接。模拟测试不代表真实转换或语音识别效果。

已安装 CLI 的 PDF 传输契约测试只连接回环模拟 API、使用假 Key，不需要订阅或真实推理：

```bash
AISW_CLAUDE_CONTRACT_TEST=1 go test ./service/aiServeWeaveAgent/claudecode \
  -run '^TestNativeCLIDocumentContract$' -count=1 -timeout=60s -v
```

开发机 Claude Code 2.1.318 已通过该契约测试；它只证明 PDF 字节进入实际 CLI 的出站请求。外部 LibreOffice、Poppler、视频解码、Whisper 转录和 Claude 理解效果，以及目标系统原生执行和线上入口，仍待有依赖和登录的 Agent 实机验收。
