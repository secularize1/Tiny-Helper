# Tiny Helper

![Tiny Helper — Small by design. Capable by nature.](assets/github-cover.webp)

**一个轻量的 Windows 本地 Agent。** 将兼容 OpenAI Chat Completions 的模型接入自己的电脑，让它查找、读取、编辑文件，执行程序和终端命令，查看实际运行结果。单文件 EXE 约 9 MB（不含模型与系统 WebView2 Runtime）；无需安装插件、Python 或 Node.js 来启动应用。

[![Windows build](https://github.com/secularize1/Tiny-Helper/actions/workflows/windows.yml/badge.svg)](https://github.com/secularize1/Tiny-Helper/actions/workflows/windows.yml)

[工程案例](#真实工程案例) ｜ [实测对比](#实测用更少的-token-完成真实工作) ｜ [下载与启动](#下载与启动)

## 下载与启动

**[⬇ 下载最新版 Windows 安装程序 · TinyHelper-Setup.exe](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper-Setup.exe)**

[便携单文件 EXE（免安装）](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper.exe)

[查看各版本 Releases](https://github.com/secularize1/Tiny-Helper/releases) ｜ [开发构建 ZIP（Actions）](https://github.com/secularize1/Tiny-Helper/actions/workflows/windows.yml)

适用 Windows 10/11 x64。建议运行安装程序，默认安装到当前用户的 `%LOCALAPPDATA%\Programs\Tiny Helper`，注册开始菜单和 Windows 设置中的“已安装的应用”；无需管理员权限。安装时可选择默认工作区（D 盘可用时自动创建 D:\Documents\Tiny Helper（即使 Documents 尚不存在）；否则使用 Windows 用户文档目录），卸载会移除程序、快捷方式、注册信息、应用缓存和更新残留，并明确询问是否一并清除本机历史、配置及保存的 API Key（选择“是”进行彻底清理，选择“否”便于重装）。工作区中的用户文件不会删除；仅安装器新建且仍为空的文件夹可由卸载器移除。便携 EXE 仍可直接运行，不需要解压或额外 DLL；没有已登记工作区时首次正常启动会自动创建上述默认目录。新对话继承当前工作区，已有用户选择和历史不会迁移。WebView2Loader 和应用及第三方许可证均已嵌入 EXE（应用设置中可查看）。如果电脑缺少系统 WebView2 Runtime，请从 [Microsoft 官方页面](https://developer.microsoft.com/en-us/microsoft-edge/webview2/#download-section) 安装 Evergreen Runtime。

当前为便携开发版本，未进行正式代码签名；Windows 可能提示未知发布者。请确认下载来自本仓库，不要关闭系统安全保护。应用不要求预先安装 Go、Node.js、Python；如需 Agent 调用 Python、Blender、Git、FFmpeg 等外部程序，仍需安装相应程序。

每个新版本在 Windows 自动测试及独立 EXE 启动验证通过后发布到 Releases。可选择下载 `SHA256SUMS.txt` 核验完整性。从 0.6.0 起可在「设置 → 应用 → 检查更新」手动检查并确认更新。程序从官方 GitHub Releases 下载并核验 SHA256，原位替换当前 EXE 后重启，历史与配置留在本机数据目录。若启动失败会尝试恢复旧版；不静默安装、不需要管理员权限。校验完整性并不等同于正式代码签名。首次从 0.5.x 升级需先退出旧版，再将下载的新 EXE 放到原位置。若已安装 0.6.1，请运行最新 Setup 覆盖安装一次，让 Windows 卸载程序也同步升级；仅原位更新 EXE 不会替换旧卸载程序。静默卸载默认保留历史和配置，显式 `/PURGEDATA=1` 才清除。仅清理应用自己管理的本地文件，发现无法确认的文件或重叠工作区会安全保留并提示；不会清除模型服务端的数据，也不会删除其他便携副本。

## 第一次使用

1. 首次打开时点击输入框下方的 **添加模型连接**（或「设置 → 模型连接」）。填写连接名称、你有权访问的 OpenAI-compatible Base URL（例如 `http://127.0.0.1:8080/v1` 或远程 HTTPS 地址）和 API Key（服务不需要密钥时留空）。应用不内置服务器、模型列表或密钥，也不会在配置前连接模型服务。不要将密钥写进仓库或聊天内容。
2. 点击 **读取模型** 保存连接并从实际服务获取模型列表，然后在输入框下方选择模型。无法获取列表时，可先保存连接再手动添加模型 ID。模型服务的资费、可用能力与限制由服务方决定。
3. 选择 **Agent** 模式，再点击 **工作区**，自动沿用默认工作区，或手动选择并应用其他本地项目文件夹。工作区仅用于文件夹选择；上下文窗口和输出上限在「设置 → 模型参数」，工具轮数、超时及修改权限在「设置 → Agent」。单纯问答可以切换到 **纯对话**；不支持原生工具调用的模型可以尝试 **兼容工具** 模式。Agent 在服务明确拒绝原生工具、且当前任务尚未执行工具、无原生工具历史时，可在本轮自动改用严格的兼容工具协议；不会自动放宽任何权限。
4. 输入任务并发送。默认外部命令逐次确认；修改文件时会显示实际差异，并遵循文件修改设置。

对 Blender 等本地软件，Agent 优先使用命令行及无窗口 Python 脚本，不需要专门插件；Windows 可从 PATH、已登记的 App Paths 和 Blender 常规安装位置找程序。实际执行仍需授权，脚本异常（即使程序退出码为 0）会标为失败，不能仅凭模型的完成宣称判断结果。

所有连接均为独立的普通用户配置，可重命名、修改、清除密钥或删除（删除只移除本机连接及密钥，保留对话和工作区文件）。升级保留现有配置。推理强度采用统一兼容参数：轻度省略可选的 `reasoning_effort`，其余三档使用 `medium`、`high`、`xhigh`；实际支持情况由模型服务决定。0.7 起，若服务明确拒绝可选的流式用量、并行调用或工具选择参数，或明确要求另一输出上限字段／非流式响应，本轮自动适配；不会自动降低推理强度、变更模型、认证或输出预算。

建议第一次用一个空的临时文件夹试运行。例如：

> 创建 hello.txt，内容为 Hello Tiny Helper，然后重新读取，确认文件内容。不要运行终端命令。

也可以让 Agent 编写 Python 脚本、执行测试，或在已安装 Blender 的电脑上生成模型。外部命令须经过你的审批，先检查脚本和参数，不要批准不熟悉的操作。

## 主要能力

- **原生桌面界面**：左侧历史、居中的新对话输入框、Markdown、推理过程（仅显示 API 实际返回的内容）、模型与四档推理强度选择，深浅主题。右上方可按需打开工作台或对话菜单；运行中发送键切换为停止键。
- **真实本地工具**：查找文件、按行读取、原样写入、精确替换；重复文本匹配失败时可列出实际文件中的有限编号候选，模型明确选择且文件仍未变化后才能进入修改流程；用户明确指定文件及唯一章节时，框架可定位到该精确候选并要求确认实际差异（即使启用了自动修改）；否则只给出候选，未明确的选择须确认，不做全局误替换。明确要求只读或不用终端的任务会收紧相应工具；算术任务按需启用精确十进制/有理数四则运算（非终端、无代码执行），普通任务不增加工具预设；可明确控制文件末尾换行。结构化程序调用将参数作为字面值传递，避免常见引号和空格问题；脚本修复任务可按需先读取用户明确指定的现有 Python 源文件；明确要求先运行再修复并复跑时，核验真实执行顺序，不自动代为执行。待创建的相对脚本缺失时先反馈前置条件，不将其误当成用户拒绝审批；重复的解释器 argv 和无效参数会被拒绝并给出正确调用格式；传统 Shell 模式依然可用于管道与重定向。
- **可核验任务工作台**：实时显示工具状态、文件变更；底部统一运行状态栏显示模型请求（含兼容重试）、工具步数、已报告 token、缓存命中和最近请求的上下文占用，点击展开输入/输出、耗时、首段等待等。速率为服务报告的输出 token 除以本地测量的请求耗时（含等待与网络），不是服务端纯解码速度；用量/缓存未返回时显示 —，部分报告会注明覆盖范围。每次文件写入后独立回读核对字节；明确要求再次读取而模型提前收尾时，框架只读补核验已经修改的文件，并标明是框架执行而非模型调用。大量程序日志会保留首尾及实际 stderr 诊断尾部，避免进度日志淹没最后异常；脚本错误后的重复无实际变化修复将有界暂停。失败的修改和终端操作不会被标记为已完成，最近的工具失败未纠正、输出截断或耗尽工具步数均显示未完成。兼容流式服务在结束标记之后重复相同结束原因并附带用量的空 assistant 尾包，仅计量、不再执行工具或拼接新内容；严格拒绝不完整工具响应、歧义 JSON 参数和重复调用 ID；同一批紧邻的相同修改/命令只执行一次，本轮不重复要求已拒绝的完全相同操作。意外退出时记录工具检查点，不自动重放。
- **小模型适配**：默认 Agent 预设约 720 tokens（估算，不含任务与历史）；上下文预算随模型配置调整，默认 8K 不是上限（界面可调整至 262,144）。精简工具契约和上下文管理，优先保留当前任务与最近结果，基于服务端报告修正估算预算。已成功的单次大文件修改在预算不足时可压缩为真实操作记录，保留原任务且避免重复发送完整源码；不压缩掉最近失败、未知或混合操作。不额外请求摘要模型。兼容工具的普通文本也逐步显示，工具 JSON 不当作回答渲染；对格式错误提供具体纠正提示，但不会从普通回答中提取命令执行。
- **文件引用与快捷键**：仅在发送时传入所选的相对路径，按需读取文件；`Ctrl+K` 搜索历史或命令，`Ctrl+P` 引用文件，`Ctrl+Shift+N` 新建对话。

## 实测：用更少的 token 完成真实工作

固定模型、同一组任务与独立验收，不以模型自己声称完成作为成功依据。下表是 2026-12-31 的小样本 Linux 实测（Windows 入口另有 CI 回归），并非通用模型榜单。

| 模型与测试集 | Tiny Helper | OpenCode 2.7.0 | 总 token（Tiny / OpenCode） |
| --- | ---: | ---: | ---: |
| Nemotron 3 Ultra 550B MoE · OpenRouter 免费端点，基础中文工作 4 项（0.7.3） | 4/4 | 3/4 | 13,509 / 30,779（−56.1%） |
| DeepSeek V4.1 Flash-1214 · 复杂文件任务 3 类 × 2 随机种子（0.7.4 候选） | 6/6 | 4/6 | 37,850 / 51,915（−27.1%） |

DeepSeek 深度任务细分（相同模型、同一授权兼容服务、种子 823/824、65,536 上下文配置、2,048 单次输出上限、文件任务不执行终端）：

| 场景 | Tiny 成功 / token | OpenCode 成功 / token |
| --- | ---: | ---: |
| 32 份长日志中定位唯一记录、读取相邻行 | 2/2 · 7,174 | 2/2 · 10,415 |
| 跨表数据汇总，两个异常订单、精确地区及总金额 | 2/2 · 15,779 | 0/2 · 20,027 |
| 多文件版本更新、局部改动与新 JSON 交付 | 2/2 · 14,897 | 2/2 · 21,473 |

统计来自实际服务报告的输入 + 输出 token；Tiny / OpenCode 分别 26 / 22 次请求。额外两轮 Python 修复任务严格核对首次真实报错、文件修改及再次执行成功，Tiny 2/2（未纳入上表，不与 OpenCode 做不等许可的比较）。0.7.3 与 OpenCode 在初次跨表统计中均产生了错误总额；0.7.4 按需增加无终端执行能力的精确算术工具后，两个种子均通过。基础测试中 OpenCode 的未通过项为缺少用户要求的最后一行换行。真实模型服务有采样与缓存差异，结果只是这批任务的观察，不能据此声称普遍领先。 公开对照脚本另用随机种子 825 在最终版本复测一次跨表统计：Tiny 得出正确总额 400（7,855 tokens），OpenCode 得出错误的 283（9,977 tokens）。

**0.7.5 局部补丁恢复。** 当原子批量编辑中的多行旧文本不匹配、且唯一未变的完整行能够可靠定位一致的局部区域时，工具会返回有上限的原文件片段；不猜测替换、不应用失败的编辑、不绕过审批。固定 DeepSeek V4.1 Flash-1214、同一 800 行生成脚本与故意过期的两项补丁，在一次实测中旧版 6 次请求 / 12,915 tokens，最终修正版 4 次 / 8,203 tokens（−36.5%），两端最终文件逐字节一致。此为单个定点用例，缓存与采样存在差异，不是广泛吞吐或质量结论。回归入口：`go test -run 'TestFailedBatchEditShowsOriginalRegionAndRecovers|TestNearbyEditExcerptIsBoundedAndNeverGuessesConflictingRegion'`。

## 真实工程案例

从交互式网页、程序化 3D 建模，到跨阶段的大型场景重建。三个案例使用 DeepSeek V4.1 Flash-1214，经 Tiny Helper 调用真实文件和程序工具，成品均经过独立检查。下表按各案例记录的服务端用量计费估算（人民币）：未缓存输入 ¥2/百万、缓存输入 ¥0.04/百万、输出 ¥8/百万；不含本地计算、渲染或未报告的请求，不代表实际账单。

| 工程 | 交付成果 | 已报告总 token | 估算模型费用 |
| --- | --- | ---: | ---: |
| [01 · Attention Lab](#project-01) | 可离线交互教学网页 | 109,836 | ¥0.12 |
| [02 · AI Accelerator](#project-02) | 可编辑 Blender 芯片场景 | 318,482 | ¥0.14–0.53¹ |
| [03 · 清华老校园](#project-03) | 多建筑、景观与道路的 Blender 场景 | 2,784,234 | ¥3.53 |
| **三个案例合计** | 不含其他实验及渲染成本 | **3,212,552** | **¥3.78–4.17** |

¹ 工程 02 仅有累计总量及缓存输入的完整汇总；未缓存输入和输出的拆分不可核实，因此列出按上述单价计算的费用上下界，而非精确费用。

<a name="project-01"></a>

### 工程 01 · Attention Lab

![通过 Tiny Helper 实际生成的交互式 Attention Lab](assets/attention-lab-demo.webp)

[下载独立 HTML 示例](examples/attention-lab.html)（下载后用浏览器打开，不联网）。DeepSeek V4.1 Flash-1214 通过 Tiny Helper 实际写入、检查与修订，无人工补写页面代码。文件 24,698 字节，8 次模型请求、12 次工具调用，约 40 秒；实测输入 100,188、输出 9,648，合计 **109,836 tokens**，输入缓存命中 82,688（82.5%）。独立浏览器测试核对了 softmax 数值、因果掩码、加权输出、默认 384 MiB KV Cache、参数联动和 390px 移动端布局；无外部请求、无页面异常。大文件的激进主动压缩试验发生重复审阅及未完整结束，未纳入正式版。不能仅以压缩后的单次请求长度衡量工作效率。

<a name="project-02"></a>

### 工程 02 · AI Accelerator

![DeepSeek 通过 Tiny Helper 调用 Blender 实际生成的芯片概念渲染](assets/accelerator-demo.webp)

[实际使用的 bpy 场景脚本](examples/accelerator_scene.py)（原测试隔离工作区为 `/work`，复现时按实际路径调整输出）。DeepSeek 生成程序化几何、材质、布光和相机，并通过 Tiny Helper 的真实程序调用完成 1100×900 Cycles CPU PNG。独立以禁用自动执行的 Blender 重新打开 `.blend`，验证 **414 个对象、312 个网格、中央 CORE、四个 Memory chiplet、4 盏灯、正交相机及渲染尺寸**。效果图不是图像生成模型生成、不是实体电路工程设计。最后一次修复与真实渲染 68,357 tokens，包含前置失败及恢复的所有尝试共有 38 次请求，其中 37 次报告用量，合计 318,482 tokens（253,440 缓存输入）。Agent 因额外验证调用被拒后仍尝试而最终显示未完成；实际场景与 PNG 已独立通过验收，**不将这次记录算作严格任务通过**。此过程发现并修复了缺失脚本过早审批、长日志掩盖 stderr 错误、重复无变化修复浪费轮次等问题。

独立验收入口：`node benchmarks/verify_attention.js examples/attention-lab.html`（需 Playwright 与 Chromium，可设置 `CHROME_PATH`）；`blender --background --disable-autoexec /path/to/chip.blend --python-exit-code 1 --python benchmarks/verify_chip.py`（只读核验对象和相机，不运行生成的脚本）。

<a name="project-03"></a>

### 工程 03 · 清华老校园实景重建

![清华二校门 · 实际 Blender GPU 渲染](assets/campus-gate.webp)

| 第二教室楼 · 建筑细节 | 日晷、大草坪与大礼堂 |
| :---: | :---: |
| [![第二教室楼](assets/campus-erjiao.webp)](assets/campus-erjiao.webp) | [![日晷与大礼堂](assets/campus-lawn.webp)](assets/campus-lawn.webp) |

![校园主轴工程鸟瞰 · 背景建筑为简模](assets/campus-overview.webp)

从二校门单体出发，逐步扩展至一教、二教、日晷、大草坪、大礼堂及周边道路和绿化。以公开实景照片及 OpenStreetMap 地理数据为参考，通过 Tiny Helper 的真实网络检索、脚本编写、Blender 命令行执行和文件修订构建场景；复杂阶段经过独立审查、人工反馈和几何/景观修正。图片为用户在本地 GPU 渲染的实际三维场景，并非生成式图片；不是一次提示词独立完成，也不是测绘级全校园复刻。

- **细节与规模：** 保留可编辑的拱券、砖墙、窗框、栏杆、铺装、路缘、树木和街道设施；以实例化的 101,051 丛草覆盖草坪（约 323 万片三维草叶），最终自包含 Blender 工程约 37 MiB。
- **长程执行：** 从真实资料检索、空间布局和材质建模到多阶段修改、故障恢复及渲染验收，持续维护同一场景而非每轮重新生成。
- **用量与成本：** 二校门单体测试 33 次报告、256,362 tokens，约 ¥0.68；随后校园扩展及相关恢复/回归累计 191 次用量报告，输入 2,341,579（其中缓存命中 1,695,744，72.4%）、输出 186,293，共 2,527,872 tokens，约 ¥2.85。两个独立测试阶段合计 **2,784,234 tokens，约 ¥3.53**。后续独立精修未追加模型调用费用；此统计不是单轮请求或纯模型自主完成的成本。

地理参考：[© OpenStreetMap contributors · ODbL](https://www.openstreetmap.org/copyright)。实景照片参考包括 [Soramimi（二教，CC BY-SA 4.0）](https://commons.wikimedia.org/wiki/File:No.2_Teaching_Building_of_Tsinghua_University.JPG)、[HoweyYuan（二教，CC BY-SA 4.0）](https://commons.wikimedia.org/wiki/File:No.2_Teaching_Building_of_Tsinghua_University_(20240707113615).jpg) 及清华大学公开校园资料。二教标牌纹理由 HoweyYuan 的上述照片裁切、透视校正而成，含该纹理的渲染图 `campus-erjiao.webp` 采用 [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/)。二校门匾额、日晷文字纹理分别取自清華匿名學生的 [二校門雪景](https://commons.wikimedia.org/wiki/File:二校門雪景.jpg) 和 [2019年清華大禮堂1](https://commons.wikimedia.org/wiki/File:2019年清華大禮堂1.jpg)（CC0，提取墨迹）。大礼堂外观还参考 [Soramimi 的实拍](https://commons.wikimedia.org/wiki/File:Grand_hall_of_Tsinghua_University.JPG)（CC BY-SA 4.0）。

## 权限与数据

- 文件工具只处理选定工作区范围内允许的普通文件；Shell 和程序调用以当前用户权限执行，**不是 OS 沙箱**。每次外部程序或命令需审批，可明确允许在同一对话、工作区、连接中重复同一调用。
- 文件变更差异会显示在本地。现有文件的最近一次修改在本次应用会话内可以确认撤销（最多 12 项、8 MiB 内存备份；已发生其他修改的文件不覆盖）。不承诺撤销新建文件或外部程序产生的变更。
- 历史和配置留在本机 `%LOCALAPPDATA%\TinyHelper`；Windows API Key 使用系统 DPAPI 加密保存。模型请求及需要读取的工作区内容仍会发送到你选择的模型 API。
- Windows 终端任务使用 Job Object 管理子进程，取消或任务结束时清理，不适合启动常驻服务。一个数据目录同一时间只允许一个实例运行。
- 终端网络请求可继承不含认证信息的环境代理。只有你批准的命令才执行；这不等于内置通用搜索引擎。

## 安全与免责声明

Tiny Helper 是开发中的本地 AI Agent，按现状提供，不保证模型输出或工具操作正确，也不保证所有文件改动可撤销。请保留重要数据备份，先在单独工作区测试；不要批准无法理解的终端、网络或程序操作。终端程序以当前用户权限运行，不是操作系统沙箱，可能改动工作区之外的文件并联网。模型可能生成不准确或有风险的指令，使用者应审查实际操作与结果。

历史和配置默认留在本机；你提交给模型的任务、所引用的文件内容及工具结果可能发送至你选择的模型 API 提供者。外部程序还可能使用网络。检查更新会联系本项目的官方 GitHub Releases，更新需明确确认。不要将无权分享的代码、密钥或个人数据交给模型。

本项目自有代码采用 [MIT 许可证](LICENSE)，第三方组件沿用各自许可证。责任限制在适用法律允许的范围内适用，不排除法律规定不得免除的责任。安装与使用并不意味着软件获得正式代码签名。

## 常见问题

| 问题 | 处理方式 |
| --- | --- |
| 看不到可执行文件 | 从上方链接下载 TinyHelper-Setup.exe（标准安装）或 TinyHelper.exe（便携版），而不是仓库源码 ZIP。 |
| 应用无法启动或界面空白 | 确认 Windows x64 及 WebView2 Evergreen Runtime。 |
| 无法连接模型或读取列表 | 核对 Base URL、API Key、服务是否在线及模型 ID；远程连接使用 HTTPS。若服务拒绝推理强度，改选其支持的档位。 |
| 任务无法操作文件 | 检查是否处于 Agent 或兼容工具模式、是否选择正确的工作区、模型是否支持工具调用。 |
| 无法调用外部程序 | 确认已安装且程序在 PATH 中，或使用明确的可执行文件路径；Windows 批处理脚本请使用 Shell 模式。 |

## 开发者构建

需要 Windows x64、WebView2 Runtime、Go（`go.mod` 指定最低版本；CI 使用 workflow 中的固定版本）。

```powershell
git clone https://github.com/secularize1/Tiny-Helper.git
cd Tiny-Helper
.\build.ps1
```

构建脚本先运行 Go 测试，再生成 `dist/release/TinyHelper.exe` 和可选的 `dist/Tiny-Helper-Windows-x64.zip`。CI 使用 `.\build.ps1 -SmokeTest -InstallerCompiler <ISCC.exe 路径>`，验证独立 EXE 原生开窗、更新回退、用户级安装与卸载。开发者也可传入 Inno Setup 编译器路径生成 `dist/release/TinyHelper-Setup.exe`；不传入时只构建便携 EXE。源码中的 `index.html` 与 Markdown 渲染器嵌入可执行文件，不需要另行启动网页服务。

### 仓库结构

- `main.go`、`context_budget.go`、`agent_helpers.go`：模型请求、任务循环与上下文预算；`provider_compat.go` 处理基于明确服务错误的协议适配。
- `workspace.go`、`tool_contract.go`、`command_*.go`：本地文件工具、参数校验和程序执行。
- `index.html`、`desktop_windows.go`：桌面界面与 Windows WebView2 入口。
- `build.ps1`、`.github/workflows/windows.yml`：本地构建和自动打包；`*_test.go` 与 `browser-test.js` 用于回归测试。
- `assets/tinyhelper.ico`：Windows 应用及安装器图标；`assets/github-cover.webp` 仅供 README 展示。界面两种主题的蜂鸟 WebP 内嵌于 `index.html`，不发起网络请求。更改图标或 DPI manifest 后，可用固定版本资源工具重建：`go install github.com/akavel/rsrc@v0.10.2`，然后 `rsrc -manifest TinyHelper.exe.manifest -ico assets/tinyhelper.ico -arch amd64 -o rsrc_windows_amd64.syso`（保留 manifest ID 1 与图标 ID 2）。
- `benchmarks/tiny_eval.py`、`benchmarks/compare_opencode.py`：真实模型任务评估与隔离的传统框架对照，不随应用打包。
- `examples/attention-lab.html` 与 `examples/accelerator_scene.py`：上述真实模型生成的演示源文件，不随应用打包；`benchmarks/verify_attention.js`、`benchmarks/verify_chip.py` 为独立验收入口。`assets/campus-*.webp` 为工程 03 的实际 GPU 渲染展示图，不随应用打包。

### Benchmark

[benchmarks/tiny_eval.py](benchmarks/tiny_eval.py) 是开发者评估脚本，不是应用运行时依赖。它需要本地兼容模型服务和 Python 3；在临时工作区执行实际任务，按磁盘字节、回读及终端输出验收，比对通过率、假完成、工具失败、请求数、耗时与报告的 token。可以固定模型权重、服务设置和随机任务种子，对比不同 Tiny Helper 版本。实际小样本测试不等同于官方通用模型排行榜。

```bash
python3 benchmarks/tiny_eval.py --binary old=/path/old --binary new=/path/new \
  --base-url http://127.0.0.1:8080/v1 --model MODEL --repeats 3 \
  --tasks inspect,workflow,edit,create,terminal,argv --results results.jsonl
```

`inspect` 测试跨文件查找及事实回报，`workflow` 验证多文件编辑、独立读回和交付内容。使用 `--mode text` 评估兼容工具协议。自然中文工作场景 `cn_create,cn_report,cn_patch,jsonmerge,scriptfix,codegen,long_find,reconcile,release_ops`，检查创建复读、只读数据分析、重复文本局部编辑、多文件数据合并、先运行报错再修复复跑、代码生成、长日志查找、跨表统计及多文件版本发布；脚本执行仅允许已知安全源代码或严格等价的 AST，终端命令必须匹配测试许可。结果分别记录模型调用与框架补核验。可选 `--tasks blender`（需要 PATH 中已安装 Blender）：只批准固定、可信的脚本命令，重新打开生成的 .blend 核验真实场景对象及随机标记，而不是只检查文件名。

Linux 可用 bubblewrap 隔离 OpenCode 2.x 执行相同的文件工作任务，禁止 shell；指定本地模型端点或你授权的本地 API 转发（固定模型、温度、种子、最大输出；不要将密钥传入脚本）。两端使用相同随机数据与验收函数：

```bash
python3 benchmarks/compare_opencode.py --tiny-binary /path/to/TinyHelper \
  --opencode-binary /path/to/opencode --base-url http://127.0.0.1:8080/v1 \
  --model MODEL --tasks long_find,reconcile,release_ops --seeds 823,824 \
  --context 65536 --output 2048 --results comparison.jsonl
```

对照脚本保留框架返回的用量字段、实际工具结果和严格验收结果；若服务方提供缓存与推理 token 的口径不同，使用固定转发端点的报告作统一计量。上例适合开发者本地/Linux 测试环境。评估原始日志、密钥、模型权重及构建输出不必提交仓库。
