# Tiny Helper

[简体中文](README.md) · English

> 1.0.0 RC2 is a testing branch, not a formal release. The latest download links still point to the published version.

**Spend tokens on the task, not the framework.**

Tiny Helper is a lightweight, local AI agent for Windows. The standalone executable is roughly **9 MB** (excluding the model and the system WebView2 Runtime). Bring your own model API and let it work with files, run local applications, and complete real projects without installing plugins. **Friendly to small models. Frugal with large ones.**

![Tiny Helper — Small by design. Capable by nature.](assets/github-cover.webp)

[![Download the latest Windows release](https://img.shields.io/badge/Download_for_Windows-latest-26734D?style=for-the-badge)](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper-Setup.exe)
[![Windows build](https://github.com/secularize1/Tiny-Helper/actions/workflows/windows.yml/badge.svg)](https://github.com/secularize1/Tiny-Helper/actions/workflows/windows.yml)

[Windows installer](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper-Setup.exe) · [Portable EXE](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper.exe) · [Benchmarks](#benchmarks) · [Real projects](#real-projects) · [Quick start](#quick-start) · [Developers](#developers)

## Why Tiny Helper?

Long-running agent tasks can accumulate overhead: verbose tool definitions, growing conversation histories, repeated file reads, and avoidable tool retries. Tiny Helper is built around **useful work per token**, rather than the number of features in the framework.

| Lightweight | Efficient | Flexible |
| :--- | :--- | :--- |
| A single ~**9 MB** executable | Default agent instructions ~**720 tokens** (estimated) | Three native API protocols; bring your own models |
| No plugins or Node.js/Python runtime required to launch | Read on demand, compact tools, reuse context | Up to 1,048,576 context and 131,072 output tokens |

- **Scale context when needed.** All newly selected models (including regular settings and manual additions) start with a target of 1,048,576 context and 131,072 output tokens, bounded by smaller limits reported by the provider. Missing metadata does not mean the model supports those limits. An explicit smaller output-limit error permits one retry at the recognized limit without changing the saved setting. Context includes both input and reserved output; limits are configurable per model, and existing settings are preserved; use the model settings reset action to restore default limits.
- **Do real work.** Find, read, write, and precisely edit workspace files. Run local programs such as Python, Blender, Git, or FFmpeg when installed, and use approved network commands for research. No application-specific plugins required. A small set of exact, read-only workspace queries (such as pwd and ls) are answered by internal file tools, without launching a shell; other commands still require scoped authorization.
- **Avoid repeated work.** Compact tool contracts, concise evidence for verified past edits, and bounded source excerpts when patches fail reduce unnecessary rereading. Long files are read in accurate, contiguous pages with explicit continuation lines; oversized single lines produce an error instead of silently truncating. Recent errors remain available, with no additional model calls for summarization.
- **Stay in control.** Compact, muted activity summaries with expandable exact tool details and collapsed provider-exposed reasoning, compact file-change statistics, on-demand diffs, and a cumulative conversation ledger with input/output tokens, weighted cache hits and coverage, user turns and model tool calls. Recent-request context, timing, and output rate are shown separately. Pending approvals appear above the composer; Alt+A focuses choices, arrow keys select, and Enter confirms the focused choice. File approval previews show the actual changes; readback verifies writes, and failures or truncation are made explicit.
- **Local by design.** A native desktop shell, Markdown, saved conversations, four reasoning-effort levels, workspaces, cancellation, standard installation, and in-place updates. Ordinary edits inside the selected workspace are automatic by default for new configurations; switch to per-edit approval under Settings → Tools & Permissions (设置 → 工具与权限). External programs and other operations requiring approval remain protected. Fresh chats automatically create separate dated subfolders under the default workspace root, while existing projects and custom folders stay where they are. Navigate or edit the next task's settings while a task is running; one execution slot keeps tool operations isolated. Fresh tool-call budgets are 128 per user turn, adjustable from 1 to 512; existing settings can be reset explicitly.

## Benchmarks

**1.0 candidate acceptance (live standard Chat Completions API):** GLM-5.4 completed a 40-row reconciliation task, verified against independent expected results; five local tests passed. 8 model requests, 13 tool steps, 56,285 total tokens (34,661 input including 11,264 cache hits; 21,624 output). The actual budget was 65,536 context / 32,768 output; the later budget-focus fix was verified locally to send an exact 8,192 output limit. Responses and Messages passed local HTTP and tool-execution tests, not live paid-model tests.

Same model. Same tasks. Independent checks. We measure **completion quality and total token consumption**, not just how few tools an agent calls.

| Fixed model and tasks | Tiny Helper | OpenCode 2.7.0 | Total token reduction |
| --- | ---: | ---: | ---: |
| Nemotron 3 Ultra 550B MoE · 4 Chinese-language tasks | **4/4** | 3/4 | **56.1%** (13,509 vs. 30,779) |
| DeepSeek V4.1 Flash-1214 · 6 complex file tasks | **6/6** | 4/6 | **27.1%** (37,850 vs. 51,915) |

**Editing a long script:** In a single controlled comparison using a fixed model, an 800-line script, and two stale patches, v0.7.5 reduced recovery overhead from 6 requests / 12,915 tokens to 4 requests / 8,203 tokens (**36.5% less**). The final files were byte-for-byte identical.

<sub>Linux measurements on 2026-12-31. These are small samples, not claims of universal superiority across tasks or models. Token counts are reported by the model service; Windows has separate CI regression tests. See the developer section for reproduction.</sub>

## Real projects

These three projects used DeepSeek V4.1 Flash-1214 through Tiny Helper's actual tools, with independent checks of the resulting artifacts.

| Project | Deliverable | Recorded total tokens | Estimated model cost (CNY) |
| --- | --- | ---: | ---: |
| [01 · Attention Lab](#project-01) | Offline interactive web app | 109,836 | ¥0.12 |
| [02 · AI Accelerator](#project-02) | Editable Blender chip scene | 318,482 | ¥0.14–0.53 |
| [03 · Tsinghua University campus reconstruction](#project-03) | A Blender scene with buildings, roads, and landscaping | 2,784,234 | ¥3.53 |
| **Total** | **Three real projects** | **3,212,552** | **¥3.78–4.17** |

<sub>Model cost estimates in Chinese yuan are based on reported usage: uncached input ¥2/million tokens, cached input ¥0.04/million, output ¥8/million. Local rendering and unreported usage are excluded. Project 02 lacks a complete input/output breakdown, so the cost is a range, not an exact bill.</sub>

<a name="project-01"></a>

### 01 · Attention Lab

![Attention Lab interactive demonstration](assets/attention-lab-demo.webp)

An offline, interactive learning tool for Transformer attention, visualizing attention weights, causal masking, and KV cache behavior. **8 model requests, 12 tool calls, approximately 40 seconds.** The model wrote the page without manual code additions. Independent browser tests covered numerical results, parameter interactions, and mobile layout. Input cache hit rate: **82.5%**.

[Try the standalone HTML example (download and open offline)](examples/attention-lab.html)

<a name="project-02"></a>

### 02 · AI Accelerator

![A concept chip scene generated through actual Blender tool execution](assets/accelerator-demo.webp)

The model wrote bpy scripts and ran Blender through Tiny Helper, building procedural geometry, materials, lighting, and cameras. The scene contains **414 objects, 312 meshes, and 4 memory chiplets**, with an 1100 × 900 Cycles render. The final successful repair and render consumed 68,357 tokens; the cumulative figure includes earlier attempts. The scene and images passed independent checks, but the final agent run did not reach a completed state and is not counted as a strict task pass. This is a conceptual visualization, not a physical chip design.

[View the bpy scene script](examples/accelerator_scene.py)

<a name="project-03"></a>

### 03 · Tsinghua University campus reconstruction

![Second Gate — actual GPU render by the user](assets/campus-gate.webp)

| No. 2 Teaching Building | Sundial, great lawn, and Grand Auditorium |
| :---: | :---: |
| [![No. 2 Teaching Building](assets/campus-erjiao.webp)](assets/campus-erjiao.webp) | [![Sundial and Grand Auditorium](assets/campus-lawn.webp)](assets/campus-lawn.webp) |

![Aerial view of the campus axis scene](assets/campus-overview.webp)

Starting with the Second Gate, the project expanded to selected teaching buildings, the Grand Auditorium, sundial, lawn, and surrounding streets. Using real photographs and OpenStreetMap geographic references, the agent researched, generated code, ran Blender, made targeted revisions, and maintained a single editable scene across stages.

**About 3.23 million instanced 3D grass blades · ~37 MiB self-contained project · ~¥3.53 cumulative model cost**

Unlike generating a single image, this project puts long-horizon context management to the test: references, architecture, materials, and numerous local revisions must stay consistent across stages. The recorded workload includes 33 usage reports for the standalone Second Gate and 191 for the expansion and related recovery regressions. The expansion stage achieved a **72.4%** input cache hit rate (approximately ¥2.85). Human feedback and independent corrections of geometry and landscaping contributed to the final result, and the displayed images were rendered on the user's GPU. This is not a one-shot, unassisted generation or a survey-grade replica of the entire campus; some background buildings use simplified geometry.

<details>
<summary>References and asset licenses</summary>

Geographic reference: [© OpenStreetMap contributors · ODbL](https://www.openstreetmap.org/copyright). Photographic references include [Soramimi (No. 2 Teaching Building, CC BY-SA 4.0)](https://commons.wikimedia.org/wiki/File:No.2_Teaching_Building_of_Tsinghua_University.JPG), [HoweyYuan (No. 2 Teaching Building, CC BY-SA 4.0)](https://commons.wikimedia.org/wiki/File:No.2_Teaching_Building_of_Tsinghua_University_(20240707113615).jpg), and publicly available Tsinghua University campus materials. The No. 2 Teaching Building sign texture was cropped and perspective-corrected from HoweyYuan's photograph; the render containing this texture, `campus-erjiao.webp`, is licensed under [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/). The Second Gate inscription and sundial lettering textures respectively use ink details extracted from [Second Gate in snow](https://commons.wikimedia.org/wiki/File:二校門雪景.jpg) and [Tsinghua Grand Auditorium, 2019](https://commons.wikimedia.org/wiki/File:2019年清華大禮堂1.jpg), by 清華匿名學生 (CC0). The auditorium exterior also references [Soramimi's photograph](https://commons.wikimedia.org/wiki/File:Grand_hall_of_Tsinghua_University.JPG) (CC BY-SA 4.0).

</details>

## Quick start

The current desktop interface is in Simplified Chinese; English labels below include key Chinese equivalents where useful.

1. Download the [Windows installer](https://github.com/secularize1/Tiny-Helper/releases/latest/download/TinyHelper-Setup.exe) and install it on Windows 10/11 x64. Administrator privileges are not required.
2. On first launch, choose a native API protocol (OpenAI Chat Completions, OpenAI Responses, or Anthropic Messages) and a provider preset or custom service. Enter your own API key (a local service may not require one), click Connect and discover models (连接并读取模型), and select your favorites. You can also add an HTTPS or local HTTP base URL later in Settings.
3. Switch to Agent mode, use the default workspace or select a project folder, and describe your task. Review and approve operations where required.

Try: `Create hello.txt in the workspace, write Hello Tiny Helper, then read it back to verify. Do not use the terminal.`

**Skills and context management.** In Settings → Skills (设置 → Skills), select and explicitly trust a local skill directory whose subfolders contain a SKILL.md with name and description frontmatter. Automatic matching is suggested when first trusting a directory; disable it or invoke a skill explicitly with `/skill-name task`. Only relevant skill bodies and bounded UTF-8 text in their `references/` directories are loaded. The app does not automatically load project skills, install plugins, or execute skill scripts; existing workspace and terminal permissions still apply. Use `/compact` to locally replace eligible, verified older file-write/edit arguments with concise historical evidence. Original conversation, failures, and recent tool groups are preserved. If nothing can safely be compacted, nothing changes. No extra model calls or general-purpose summaries are used. Compaction also runs as needed under high context pressure.

**API protocols.** Chat Completions uses `/chat/completions`; Responses uses `/responses` with `store:false` and preserves necessary encrypted reasoning items; Anthropic Messages uses `/messages`, with paginated discovery and separate cache-creation usage. All use Tiny Helper's own local tools and permissions, not hosted provider tools. Reasoning support depends on the provider. Anthropic signed reasoning is kept only within the active run; after interruption the app retains visible records and files, and a new task verifies the workspace rather than replaying an expired tool chain. Protocols have passed local HTTP regressions, not every vendor/model combination.

Tiny Helper bundles neither models nor API keys nor a model service. Model costs and capabilities depend on your provider. Try compatible tool mode if native Chat Completions tool calling is unsupported. The connection protocol is explicit; authentication failures do not trigger guessing other protocols. Windows requires the [WebView2 Evergreen Runtime](https://developer.microsoft.com/en-us/microsoft-edge/webview2/#download-section). Applications such as Blender must be installed locally before the agent can run them.

### Installation and updates

The default install path is `%LOCALAPPDATA%\Programs\Tiny Helper`. The installer-selected workspace root takes precedence; otherwise the app prefers `D:\Documents\Tiny Helper` and falls back to the user's Documents folder. New conversations use separate date/chat-ID subfolders.

Check for updates in Settings. Downloads show progress and checksum verification, support bounded retries and safe resume for brief network interruptions, and can be cancelled before replacement. Updates replace the existing installation in place after SHA256 verification, with rollback when necessary. If GitHub remains unreachable, copy the official installer URL, verify its checksum, and install manually when connectivity returns. Uninstallation can remove app data but does not delete your workspace.

**Current public builds are not formally code-signed.** Windows may show an unknown-publisher warning. Download only from this repository.

## Safety and disclaimer

Tiny Helper is a local AI agent under development, provided as-is. Model output and tool actions may be incorrect; not all changes can be undone. File tools are confined to the selected workspace. New configurations allow ordinary file edits automatically by default; disable this in Settings → Tools & Permissions (设置 → 工具与权限) to review every edit. Existing settings retain their original choices. Shell commands and external applications run with your current user privileges and **are not OS-sandboxed**: they may modify files outside the workspace or access the network. Back up important data, test in a separate workspace, and inspect commands and diffs before approval, and never approve operations you do not understand.

Conversation history and settings are stored locally in `%LOCALAPPDATA%\TinyHelper`. Windows uses DPAPI to protect saved API keys. Model requests, referenced file content, and tool results are sent to your chosen model service; external applications may connect to the network. Checking for updates contacts official GitHub Releases; installing an update requires explicit confirmation. Do not submit code, secrets, or personal data you are not authorized to share. Project code is licensed under the [MIT License](LICENSE); third-party components and assets retain their respective licenses. Liability limitations apply only to the extent permitted by applicable law. Installation and use do not establish formal code-signing status.

## Developers

Windows x64, Go (minimum version in `go.mod`), and WebView2 Runtime. Building the installer also requires Inno Setup.

```powershell
git clone https://github.com/secularize1/Tiny-Helper.git
cd Tiny-Helper
.\build.ps1
```

The build produces `dist/release/TinyHelper.exe`. Pass `-InstallerCompiler <path-to-ISCC.exe>` to create the standard installer. CI uses `-SmokeTest` to verify the native window, updating, installation, and uninstallation. The main Go components deliberately stay in one package to avoid unnecessary abstraction layers:

```text
app/            Agent core, model protocols, tools, Windows entry point, Go tests
  web/          Embedded desktop interface and Markdown renderer
tests/          Browser integration tests
installer/      Windows installer configuration
benchmarks/     Model evaluations, framework comparisons, independent checks
examples/       Runnable project examples
assets/         Application icon and README images
licenses/       Third-party licenses
build.ps1       Windows build, packaging, and tests
notices.go      Embedded project and third-party licenses
```

Run Go tests with `go test ./...`. On Linux, build a test entry point using `go build -o TinyHelper-linux ./app` and run `node tests/browser-test.js` (Node.js, Playwright, and Chromium are developer-only dependencies). The interface is embedded in the executable; no separate web server setup is required. When changing the Windows icon or manifest, rebuild the resource using `github.com/akavel/rsrc@v0.10.2`:

```powershell
rsrc -manifest app/TinyHelper.exe.manifest -ico assets/tinyhelper.ico -arch amd64 -o app/rsrc_windows_amd64.syso
```

**Large-context regression (local mock service, not a real model benchmark):** `go test ./app -run 'TestLarge|TestRunBodyBounds'` verifies the 1,048,576 / 131,072 request configuration, actual prompts over 2 MiB, responses/reasoning over 1 MiB, streaming and non-streaming paths, size-limit rejection, and history reload. Independent byte and time limits remain in force. Very long responses are retained in full as plain text, with on-demand Markdown rendering. Model-limit settings: `node tests/model-limits-test.js`.

### Reproducible benchmarks

[`benchmarks/tiny_eval.py`](benchmarks/tiny_eval.py) supports fixed models, seeds, tasks, and strict result checks. [`benchmarks/compare_opencode.py`](benchmarks/compare_opencode.py) compares frameworks with the same model and test data. Tasks run in isolated directories, and success is based on actual file bytes, program results, tool status, and service-reported usage, not the model's self-assessment.

```bash
python3 benchmarks/compare_opencode.py --tiny-binary /path/to/TinyHelper \
  --opencode-binary /path/to/opencode --base-url http://127.0.0.1:8080/v1 \
  --model MODEL --tasks long_find,reconcile,release_ops --seeds 823,824 \
  --context 65536 --output 2048 --results comparison.jsonl
```

<details>
<summary>Detailed results and methodology</summary>

The DeepSeek comparison used the same compatible provider, seeds 823/824, 65,536 context tokens, and a 2,048-token output limit per request. Terminal access was disabled for these file tasks. Tiny Helper and OpenCode made 26 and 22 actual requests, respectively. Total usage is input plus output tokens. The UI's output rate is reported output tokens divided by local request time, including network and waiting time; it is not pure model decoding throughput.

| Task | Tiny Helper passes / tokens | OpenCode passes / tokens |
| --- | ---: | ---: |
| Find one unique record across 32 large logs | 2/2 · 7,174 | 2/2 · 10,415 |
| Reconcile cross-table statistics and anomalous orders | 2/2 · 15,779 | 0/2 · 20,027 |
| Targeted multi-file edits and JSON delivery | 2/2 · 14,897 | 2/2 · 21,473 |

The initial comparison used v0.7.3; the DeepSeek comparison used the v0.7.4 candidate. An additional cross-table trial with seed 825 returned the correct total of 400 with Tiny Helper (7,855 tokens), versus OpenCode's 283 (9,977 tokens). Two Python repair trials passed 2/2 and were not included in the comparison. v0.7.5 patch recovery regression:

```bash
go test ./app -run 'TestFailedBatchEditShowsOriginalRegionAndRecovers|TestNearbyEditExcerptIsBoundedAndNeverGuessesConflictingRegion'
```

Independent artifact checks:

- `node benchmarks/verify_attention.js examples/attention-lab.html` (requires Playwright and Chromium).
- `blender --background --disable-autoexec /path/to/chip.blend --python-exit-code 1 --python benchmarks/verify_chip.py` (read-only scene verification).

Real evaluations require Python 3 and an authorized model endpoint. The Linux comparison isolates OpenCode with bubblewrap. Do not commit API keys, model weights, build artifacts, or raw evaluation logs.

</details>
