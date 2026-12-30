# Tiny Helper

极轻量的 Windows 本地 Agent，接入任何兼容 OpenAI Chat Completions 的模型服务。内置文件查找、读取、精确编辑、Shell 与任务上下文管理，无插件、无额外规划模型。默认预设约 442 tokens（估算）。

## 使用

打开 Windows x64 便携包，选择连接（默认知音）和模型，配置自己的 API Key。Agent 模式选择本地工作目录；可搜索并引用具体文件，仅在发送时加入相对路径，按需读取；也可以使用纯对话。文件内容只发送至指定的模型 API。交互默认逐次确认外部命令，文件权限与上下文预算可调。成功的文件写入与修改有本地差异审查和任务汇总，终端命令中的变化不计入。历史和加密凭据留在本地；Shell 按用户权限运行，不是 OS 沙箱。命令输出实时显示；Windows 命令及其子进程由独立 Job Object 管理，停止任务或命令结束时清理，不适合启动常驻服务。意外退出后保留工具检查点，区分已完成、结果未知和未执行的操作，由用户选择继续，不自动重放。同一数据目录只能运行一个实例，异常退出后系统自动释放锁。

## 构建

Windows 10/11 x64，系统已安装 WebView2 Evergreen Runtime。

```powershell
.\build.ps1
```

脚本运行测试，然后在 `dist/` 下生成 Windows 便携 ZIP。GitHub Actions 自动构建的产物可在 Actions 页面下载。运行时无需 Go、Python、Node.js 或插件。
