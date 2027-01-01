# Tiny Helper

简体中文 · [English](README.en.md)

> 1.0.0 RC2 候选分支：用于验收与 Windows 构建，尚未作为正式发布。下方 latest 下载仍指向现有已发布版本。

**让模型干活，而不是让框架消耗模型。**

一个约 9 MB 的 Windows 本地 Agent（不含模型与系统 WebView2 Runtime）。无需插件，连接自己的大模型，让它操作文件、调用本地程序并完成真实工程。**对小模型友好，对大模型节省。**

![Tiny Helper — Small by design. Capable by nature.](assets/github-cover.webp)

[![下载 Windows 最新版](https://img.shields.io/badge/Download_for_Windows-latest-26734D?style=for-the-badge)](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper-Setup.exe)
[![Windows build](https://github.com/secularize1/Tiny-Helper/actions/workflows/windows.yml/badge.svg)](https://github.com/secularize1/Tiny-Helper/actions/workflows/windows.yml)

[Windows 安装版](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper-Setup.exe) · [便携 EXE](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper.exe) · [模型实测](#模型实测) · [真实工程](#真实工程) · [快速开始](#快速开始) · [开发者](#开发者)

## 为什么是 Tiny Helper？

现有大型 Agent 的长程任务常常面临冗长的工具预设、不断增长的对话上下文、反复读取源码和无效工具重试。一旦每一轮都携带这些开销，工具调用越复杂、任务越长，Token 浪费越容易累积。而Tiny Helper 从一开始就围绕**单位 Token 的有效工作量**设计，而非堆叠功能，这将给你的Agent使用带来轻量化且高质的体验！

| 轻量 | 高效 | 通用 |
| :--- | :--- | :--- |
| 约 **9 MB** 单文件 EXE | 默认 Agent 预设约 **720 tokens**（估算） | 三种原生 API 协议，模型自由选 |
| 无插件、无需 Node.js/Python 启动 | 按需读取、精简工具、复用上下文 | 支持 1,048,576 上下文 / 131,072 输出 |

- **大上下文按需使用。** 已有配置保持原值；所有新选定模型（含普通设置和手动添加）使用 1,048,576 / 131,072 初始目标，按模型已声明的较小上限调整，未声明上限不代表模型支持。服务明确返回较小输出上限时，本轮按可识别上限重试一次，不改写保存设置；无法确定上限时可直接调整模型参数。上下文包含输入及预留输出，模型参数可独立调整，并可一键恢复默认上限。
- **真正动手。** 查找、读取、写入、精确编辑文件，执行终端与 Python、Blender、Git、FFmpeg 等已安装程序，可经批准的网络命令检索资料。无需为每个软件安装专属插件。精确的 pwd、ls 等简单只读查询由内部文件工具完成，不启动 Shell；其他命令仍按作用域审批。
- **减少重复工作。** 紧凑工具契约，成功操作按需压缩为可核验记录；在编辑匹配失败时返回有限原文件片段，避免为一处修改反复读取整个大文件。长文件按真实连续行区间分页并提示下一起始行，超长单行无法完整读取时明确报错。保留最近错误，不额外调用摘要模型。
- **每一步都看得见。** 默认只显示简洁的工具活动摘要与折叠推理，详细操作记录按需展开；紧凑文件变更统计与按需差异审阅、对话累计轮次、模型工具调用、输入输出 Token、加权缓存命中率及报告覆盖率；上下文占用、请求耗时和输出速率单独显示最近请求。底部悬浮审批支持 Alt+A 聚焦选项、方向键切换与 Enter 确认。待确认的修改仍展示实际差异，可按需查看完整内容。写入后独立回读，失败和截断有明确状态。
- **本机优先。** 原生桌面外壳、Markdown、会话历史、支持时的四档推理强度、工作区、停止控制、标准安装和原位更新。历史与配置本地保存。新建配置默认自动执行所选工作区内的普通文件修改，可在“设置 → 工具与权限”中切换为逐次确认；外部程序和必须确认的操作仍需审批。新对话在应用默认工作区根目录下自动创建按日期、对话独立的子目录（如 2027-01-01/chat-…）；已有工程与手动指定目录不移动、不覆盖。任务运行时可切换聊天、保存草稿与调整下一任务参数，执行仍保持单任务槽。新配置每轮默认允许 128 次模型工具调用，可在 1–512 间调整；已有设置保留，可一键恢复默认。

## 模型实测

同一模型、同一任务、独立验收。比起单纯减少工具调用次数，我们更看重**完成任务的质量与总 Token 消耗**。

**1.0 候选验收（实际标准 Chat Completions API）：** GLM-5.4 完成 40 行对账结果并由独立预期值逐行核验，生成的 5 项本地测试全部通过；8 次模型请求、13 个工具步骤、56,285 总 tokens（34,661 输入，其中 11,264 缓存命中；21,624 输出）。当次实际请求预算为 65,536 上下文 / 32,768 输出；随后修复预算输入的焦点竞态，本地 HTTP 回归核验设置的 8,192 输出精确送达。Responses 与 Messages 的协议验收使用本地真实 HTTP 流和工具执行测试，未将其描述为实际付费模型结果。

| 固定模型 · 测试任务 | Tiny Helper | OpenCode 2.7.0 | Tiny 总 Token 节省 |
| --- | ---: | ---: | ---: |
| Nemotron 3 Ultra 550B MoE · 4 项中文工作 | **4/4** | 3/4 | **56.1%**（13,509 vs 30,779） |
| DeepSeek V4.1 Flash-1214 · 6 项复杂文件工作 | **6/6** | 4/6 | **27.1%**（37,850 vs 51,915） |

**长脚本局部修改：** 在固定模型、800 行脚本与两项过期补丁的单次对照中，0.7.5 将恢复开销由 6 次请求 / 12,915 tokens 降至 4 次 / 8,203 tokens（**−36.5%**），最终文件逐字节相同。

<sub>2026-12-31 Linux 实测，小样本，不代表所有模型或任务的普遍优势。真实用量来自模型服务报告，Windows 入口另有 CI 回归；复现方法见开发者部分。</sub>

## 真实工程

下列三个案例使用 DeepSeek V4.1 Flash-1214，通过 Tiny Helper 调用实际工具，成果均经过独立验收。

| 工程 | 实际交付 | 记录的总 Token | 估算模型费用 |
| --- | --- | ---: | ---: |
| [01 · Attention Lab](#project-01) | 离线交互网页 | 109,836 | ¥0.12 |
| [02 · AI Accelerator](#project-02) | 可编辑 Blender 芯片场景 | 318,482 | ¥0.14–0.53 |
| [03 · 清华校园典型场景复现](#project-03) | 多建筑、道路与景观的 Blender 工程 | 2,784,234 | ¥3.53 |
| **合计** | **三个真实工程** | **3,212,552** | **¥3.78–4.17** |

<sub>费用为已报告模型用量的参考估算，未缓存输入 ¥2/百万、缓存输入 ¥0.04/百万、输出 ¥8/百万；不含本地渲染与未报告用量。工程 02 缺完整输入/输出拆分，因此列上下界，不冒充精确账单。</sub>

<a name="project-01"></a>

### 01 · Attention Lab

![Attention Lab 交互演示](assets/attention-lab-demo.webp)

一个可离线运行的 Transformer Attention 教学网页。交互展示注意力权重、因果掩码与 KV Cache；**8 次模型请求、12 次工具调用、约 40 秒**。模型完成页面代码，无人工补写；独立浏览器验收覆盖数值运算、参数联动和移动端布局。输入缓存命中 **82.5%**。

[体验独立 HTML 示例（下载后离线打开）](examples/attention-lab.html)

<a name="project-02"></a>

### 02 · AI Accelerator

![Tiny Helper 真实调用 Blender 生成芯片概念场景](assets/accelerator-demo.webp)

从程序化几何到材质、布光和相机，模型编写 bpy 脚本并通过 Tiny Helper 调用 Blender。实际场景含 **414 个对象、312 个网格、4 个 Memory chiplet**，产出 1100×900 Cycles 渲染。最终有效修复与渲染用量 68,357 tokens；累计用量包含前置尝试。场景及图片独立验收通过，最终 Agent 状态未完成，不计严格任务通过；不是实体芯片电路设计。

[查看 bpy 场景脚本](examples/accelerator_scene.py)

<a name="project-03"></a>

### 03 · 清华校园典型场景复现

![二校门 · 用户 GPU 实际渲染](assets/campus-gate.webp)

| 第二教室楼 | 日晷、大草坪与大礼堂 |
| :---: | :---: |
| [![第二教室楼](assets/campus-erjiao.webp)](assets/campus-erjiao.webp) | [![日晷与大礼堂](assets/campus-lawn.webp)](assets/campus-lawn.webp) |

![校园主轴工程鸟瞰](assets/campus-overview.webp)

从二校门单体扩展至教学楼、大礼堂、日晷、草坪及周边道路。基于实地照片和 OpenStreetMap 地理资料，通过检索、代码生成、Blender 实际执行、局部修改与渲染验收，持续维护同一个可编辑场景。

**约 323 万片实例化三维草叶 · 约 37 MiB 自包含工程 · 约 ¥3.53 累计模型费用**

相比一次生成图片，这类工程更考验 Agent 的长程上下文管理：资料、建筑几何、材质和众多局部修改需要跨阶段协调，任何重复读取或无效工具循环，都可能迅速放大 Token 开销。该案例记录二校门单体 33 次、校园扩展及相关恢复回归 191 次真实用量报告，扩展阶段输入缓存命中 **72.4%**（约 ¥2.85）。成果经过人工反馈与独立几何、景观纠错，展示图均为用户 GPU 渲染；并非无干预一轮生成或测绘级全校园复刻。背景部分建筑为简模。

<details>
<summary>场景参考与素材许可</summary>

地理参考：[© OpenStreetMap contributors · ODbL](https://www.openstreetmap.org/copyright)。实景照片参考包括 [Soramimi（二教，CC BY-SA 4.0）](https://commons.wikimedia.org/wiki/File:No.2_Teaching_Building_of_Tsinghua_University.JPG)、[HoweyYuan（二教，CC BY-SA 4.0）](https://commons.wikimedia.org/wiki/File:No.2_Teaching_Building_of_Tsinghua_University_(20240707113615).jpg) 及清华大学公开校园资料。二教标牌纹理由 HoweyYuan 的上述照片裁切、透视校正而成，含该纹理的渲染图 `campus-erjiao.webp` 采用 [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/)。二校门匾额、日晷文字纹理分别取自清華匿名學生的 [二校門雪景](https://commons.wikimedia.org/wiki/File:二校門雪景.jpg) 和 [2019年清華大禮堂1](https://commons.wikimedia.org/wiki/File:2019年清華大禮堂1.jpg)（CC0，提取墨迹）。大礼堂外观还参考 [Soramimi 的实拍](https://commons.wikimedia.org/wiki/File:Grand_hall_of_Tsinghua_University.JPG)（CC BY-SA 4.0）。

</details>

## 快速开始

1. 下载 [Windows 安装版](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper-Setup.exe) 并安装（Windows 10/11 x64，无需管理员权限）。
2. 首次启动跟随引导选择 OpenAI、OpenRouter、DeepSeek、Groq、Gemini、Anthropic 或自定义服务，填写自己的 API Key（本机服务可无密钥），点击「连接并读取模型」，勾选常用模型。也可稍后在设置中添加 HTTPS 或本机 HTTP Base URL，并明确选择 Chat Completions、OpenAI Responses 或 Anthropic Messages。
3. 切换至 Agent，使用默认工作区或指定项目文件夹，输入任务；按需批准实际文件修改与程序调用。

例如：`在工作区创建 hello.txt，写入 Hello Tiny Helper，再读取确认，不要使用终端。`

**接口协议：** Chat Completions 使用 `/chat/completions`；Responses 使用 `/responses`、无服务器会话存储（`store:false`），保留必需的加密推理项目；Anthropic Messages 使用 `/messages`，支持分页模型目录和独立缓存写入用量。均只接入 Tiny Helper 的本地工具与权限，不开启供应商托管工具。推理强度是否支持由服务决定，Responses 轻度采用服务默认、Messages 本版由服务控制；签名推理仅在当次运行内使用，意外中断后会保留可见记录与文件，从新任务核验，不重放失效的工具链。三种协议经过本地 HTTP 与工具回归测试，不代表每个模型或兼容网关均已通过付费实测。

**Skills 与上下文管理：** 在「设置 → Skills」选择并信任本地技能文件夹（各子目录包含带 name、description frontmatter 的 SKILL.md），首次选择文件夹默认建议开启自动匹配，也可关闭并在输入框输入 `/技能名 任务`。框架只在匹配时读取技能正文，支持按需读取选定技能的 `references/` 内有限 UTF-8 文本；不会自动加载项目技能、安装插件或执行脚本，原有工作区及终端权限不变。输入 `/compact` 可在本地将符合条件的、已验证旧文件写入/编辑长参数转换为简短历史证据，保留原始对话、失败记录和近期工具组；没有安全可压缩内容时不做改动。它不是调用模型生成通用摘要，不额外消耗模型 Token；上下文压力较高时自动按需压缩。

Tiny Helper 不内置模型、密钥或模型服务；模型费用与功能取决于供应商。原生工具不兼容时可尝试兼容工具模式。协议由连接固定，不会在认证失败后猜测其他接口。Windows 系统需要 [WebView2 Evergreen Runtime](https://developer.microsoft.com/en-us/microsoft-edge/webview2/#download-section)；Agent 操作 Blender 等软件时需本机已安装相应程序。

### 安装与更新

安装路径默认 `%LOCALAPPDATA%\Programs\Tiny Helper`；工作区根目录采用安装时指定的路径；未指定时优先 `D:\Documents\Tiny Helper`，否则使用用户文档目录。新对话使用日期与稳定对话 ID 的独立子目录。设置中可检查更新：显示下载与校验进度，短暂网络中断时有限重试与安全续传，可在替换前取消；校验 SHA256 后原位覆盖并在必要时回退。若 GitHub 持续不可达，可复制官方安装包地址，在网络可用时自行核对校验值并安装；卸载可选择清除应用数据，但不会删除用户工作区。尚未正式代码签名，Windows 可能提示未知发布者，请始终通过本仓库下载。

## 安全与免责声明

Tiny Helper 是开发中的本地 AI Agent，按现状提供，不保证模型输出或工具操作正确，也不保证所有改动可撤销。文件工具限制在选定工作区；新建配置默认允许普通文件修改自动执行，可在“设置 → 工具与权限”中关闭此选项以逐次确认。已有配置保留原选择。Shell 和外部程序以当前用户权限运行，**不是操作系统沙箱**，可能改动工作区外文件或联网。请备份重要数据，先在单独工作区测试，审批前检查命令与差异，不要批准无法理解的操作。

历史、配置保存在本机 `%LOCALAPPDATA%\TinyHelper`，Windows API Key 使用系统 DPAPI 加密保存。模型请求、引用文件及工具结果会发往你选用的模型服务；外部程序可能联网。检查更新会联系官方 GitHub Releases，更新需明确确认。不要提交无权分享的代码、密钥或个人数据。自有代码采用 [MIT 许可证](LICENSE)，第三方组件和素材遵循各自许可，责任限制仅在适用法律允许的范围内适用。安装与使用并不意味着软件获得正式代码签名。

## 开发者

Windows x64 + Go（最低版本见 `go.mod`）及 WebView2 Runtime。安装版构建需 Inno Setup。

```powershell
git clone https://github.com/secularize1/Tiny-Helper.git
cd Tiny-Helper
.\build.ps1
```

构建输出 `dist/release/TinyHelper.exe`；传入 `-InstallerCompiler <ISCC.exe 路径>` 可生成标准安装版。CI 使用 `-SmokeTest` 同时验证原生窗口、更新及安装卸载。核心 Go 包保持同一包内，以避免为轻量框架引入不必要的跨包层级：

```text
app/            Agent 核心、模型协议、工具、Windows 入口及 Go 测试
  web/          内嵌桌面界面与 Markdown 渲染器
tests/          浏览器集成测试
installer/      Windows 安装配置
benchmarks/     模型评估、框架对照与独立验收
examples/       可运行的工程示例
assets/         应用图标与 README 展示素材
licenses/       第三方许可
build.ps1       Windows 构建、打包与测试入口
notices.go      嵌入自有及第三方许可证
```

`go test ./...` 运行 Go 单元及回归测试；Linux 可用 `go build -o TinyHelper-linux ./app` 构建测试入口并运行 `node tests/browser-test.js`（需 Node.js、Playwright 与 Chromium，仅开发者使用）。前端嵌入 EXE，无需另起网页服务。修改 Windows 图标或 manifest 时，可使用 `github.com/akavel/rsrc@v0.10.2` 重建资源：`rsrc -manifest app/TinyHelper.exe.manifest -ico assets/tinyhelper.ico -arch amd64 -o app/rsrc_windows_amd64.syso`。

**大上下文回归（本机 mock 服务，不是实际模型跑分）：** `go test ./app -run 'TestLarge|TestRunBodyBounds'`，验证 1,048,576 / 131,072 请求配置、超过 2 MiB 的实际提示、超过 1 MiB 的回答与推理、流式/非流式、超限拒绝和重启历史回读。独立字节及时限保护仍生效；超长回复完整保留纯文本，可按需渲染 Markdown。设置逻辑：`node tests/model-limits-test.js`。

### 可复现 Benchmark

[benchmarks/tiny_eval.py](benchmarks/tiny_eval.py) 支持固定模型、种子、任务与严格结果验收；[benchmarks/compare_opencode.py](benchmarks/compare_opencode.py) 用于同模型、同测试数据对照。任务在隔离目录执行，按实际文件字节、程序结果、工具状态与服务端用量判定，不以模型自述为成功。

```bash
python3 benchmarks/compare_opencode.py --tiny-binary /path/to/TinyHelper \
  --opencode-binary /path/to/opencode --base-url http://127.0.0.1:8080/v1 \
  --model MODEL --tasks long_find,reconcile,release_ops --seeds 823,824 \
  --context 65536 --output 2048 --results comparison.jsonl
```

<details>
<summary>测试口径与详细结果</summary>

DeepSeek 对照采用同一个兼容服务、种子 823/824、65,536 上下文、2,048 单次输出上限，文件任务禁止终端；Tiny / OpenCode 真实请求分别 26 / 22 次。使用输入 + 输出 token 作为总用量；界面输出速率是报告的输出 token 除以本地请求耗时（含网络与等待），不是纯解码吞吐。

| 任务 | Tiny 成功 / Token | OpenCode 成功 / Token |
| --- | ---: | ---: |
| 32 份长日志定位唯一记录 | 2/2 · 7,174 | 2/2 · 10,415 |
| 跨表数据统计与异常订单 | 2/2 · 15,779 | 0/2 · 20,027 |
| 多文件局部修改与 JSON 交付 | 2/2 · 14,897 | 2/2 · 21,473 |

基础对照为 0.7.3，DeepSeek 为 0.7.4 候选。额外种子 825 的跨表复测：Tiny 正确总额 400（7,855 tokens），OpenCode 总额 283（9,977 tokens）。两轮 Python 修复任务 2/2（未纳入对照）。0.7.5 局部补丁恢复回归检查：
`go test ./app -run 'TestFailedBatchEditShowsOriginalRegionAndRecovers|TestNearbyEditExcerptIsBoundedAndNeverGuessesConflictingRegion'`。

独立成果验收：

- `node benchmarks/verify_attention.js examples/attention-lab.html`（需 Playwright 与 Chromium）。
- `blender --background --disable-autoexec /path/to/chip.blend --python-exit-code 1 --python benchmarks/verify_chip.py`（只读核验场景）。

真实评估需要 Python 3、自行授权的模型端点；Linux 对照使用 bubblewrap 隔离 OpenCode。不要将密钥、模型权重、构建输出或评估原始日志提交仓库。

</details>
