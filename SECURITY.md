# 安全政策 / Security policy

[报告漏洞](#报告漏洞) · [English](#reporting-a-vulnerability)

## 报告漏洞

**不要在公开 Issue、PR 或讨论中披露漏洞。** 如果仓库的 [Security 页面](https://github.com/yaocccc/mogu/security)提供 **Report a vulnerability**，请用它私密报告。没有这个按钮时，请等待维护者提供可核实的私密渠道。

- **请提供：** 受影响的版本或提交、组件、预期与实际行为、潜在影响，以及使用虚构数据的最小复现步骤。
- **请勿提供：** token、配对链接和 PIN、原始日志、私有项目或会话数据。

Mogu 不是沙箱。通过认证的客户端能以后台服务账号的权限运行工具。如果发现可以绕过认证或超出[已说明的信任范围](docs/configuration.zh-CN.md#审批与信任)，请私下报告。项目不公布接收安全修复的版本列表，也不承诺响应时间。

## Reporting a vulnerability

**Don't disclose vulnerabilities in public issues, pull requests, or discussions.** Use **Report a vulnerability** on the repository's [Security page](https://github.com/yaocccc/mogu/security) if available. Otherwise, wait for the maintainers to provide a verified private channel.

- **Include:** Affected version or commit, component, expected and observed behavior, likely impact, and minimal steps using synthetic data.
- **Omit:** Tokens, pairing links and PINs, raw logs, and private project or session data.

Mogu isn't a sandbox. Authenticated clients can run tools with the service user's permissions. Privately report ways to bypass authentication or cross a [documented trust boundary](docs/configuration.md#approvals-and-trust). The project doesn't publish a list of versions that receive security fixes or promise a response time.
