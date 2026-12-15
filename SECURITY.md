# Security policy / 安全政策

## Reporting a vulnerability

On the repository’s [Security page](https://github.com/yaocccc/mogu/security), use **Report a vulnerability** only if GitHub offers that private reporting option. It was not enabled when this policy was written. If it is still unavailable, wait for the maintainers to provide a verified private channel. Do not post the report or its details in public issues, pull requests, or discussions.

In a private report, include the affected version or commit, the component, expected and observed behavior, likely impact, and minimal steps using synthetic data. Omit tokens, pairing links and PINs, raw logs, and private project or session data.

Mogu is not a sandbox. An authenticated client can run backend tools with the daemon user’s permissions; report ways to bypass authentication or cross a documented trust boundary. The project does not publish a list of versions that receive security fixes or promise a response time.

## 报告漏洞

仅当仓库的 [Security 页面](https://github.com/yaocccc/mogu/security)提供 **Report a vulnerability** 按钮时，才通过 GitHub 私密报告。撰写本政策时，该功能尚未启用。如果仍不可用，请等待维护者提供可确认归属的私密渠道。不要在公开 Issue、PR 或讨论中发布报告或披露细节。

私密报告请注明受影响的版本或提交、涉及的组件、预期与实际行为、可能的影响，以及使用虚构数据的最小复现步骤。不要附上 token、配对链接或 PIN、原始日志、私有项目或会话数据。

Mogu 不是沙箱。通过认证的客户端可以用 daemon 用户的权限运行后端工具；如果发现可以绕过认证或跨越已说明的信任边界，请报告。项目不公布接收安全修复的版本列表，也不承诺响应时间。
