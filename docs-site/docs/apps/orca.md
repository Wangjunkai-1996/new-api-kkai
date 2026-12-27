---
title: "在 Orca 中使用 Gemini"
description: "Windows 和 macOS 本机用户通过 Antigravity CLI 接入 KKAI 的 Gemini，配置环境变量、选择密钥并核对使用日志。"
outline: [2, 3]
---

# 在 Orca 中使用 Gemini

想在 Orca 的聊天窗口里选择 Gemini 模型，请使用 **Antigravity** 智能体。它通过 Google 的 Antigravity CLI（`agy`）连接 KKAI。无需安装 CC Switch，也不用改 Claude Code 的设置。

本页适用于 Windows 和 macOS 的**本机聊天**。Windows 用户请选择本机运行环境。WSL、SSH 和远程工作区的设置位置可能不同。

## 1. 准备 Orca 和 Antigravity

安装 [Orca 桌面版](https://orca.dev/download)，打开 **设置 → 智能体（Agents）**。如果「已安装」里有 Antigravity，直接进入第 2 步。

如果找不到 Antigravity，请打开 [Google 官方安装页](https://antigravity.google/docs/getting-started?tab=cli)，选择 **CLI**，按系统操作。

| 系统 | 在哪里运行安装页的命令 |
| --- | --- |
| Windows | 从开始菜单打开 PowerShell，使用 Windows (PowerShell) 命令 |
| macOS | 打开「终端」，使用 macOS 命令 |

装好后重新打开终端，运行 `agy --version`。看到版本号后，完全退出并重新打开 Orca，再到「智能体」页面检查。只安装 Antigravity 桌面应用或 Gemini CLI 不能代替 `agy`。

## 2. 准备一枚专用密钥

打开 [API 密钥](https://api.kkai.win/keys/)，选择或新建一枚有 Gemini 模型权限的密钥。建议单独命名为 Orca 并设置额度上限。先不要复制密钥，下一步要先复制配置。

::: warning 之前用过 Google 密钥？
Orca 会优先使用账户页中保存的密钥。先检查「设置 → 账户 → Antigravity」。如果显示已保存或已加密的 Gemini 密钥，请先暂停，避免将 Google 密钥发到 KKAI。确认能找回原密钥并决定切换后，再从 Orca 中移除原密钥。需要保留原配置时，请勿继续改地址。
:::

## 3. 在智能体的「环境」里填写两项

打开 **设置 → 智能体 → Antigravity → 环境（Environment）**。以下内容只粘贴到这个输入框，勿粘贴到终端、「命令」或「参数」。

1. 复制下面一整行，保留两个变量中间的空格。若框内已有其他变量，保留它们，用空格分隔。同名变量请更新原值。
2. 回到 [API 密钥](https://api.kkai.win/keys/)，复制自己的 KKAI 密钥，紧跟在最后的 `=` 后粘贴，不加空格或换行。
3. 按回车保存。检查地址是 `https://api.kkai.win`，不要添加 `/v1`、`/v1beta` 或其他路径。

```text
GOOGLE_GEMINI_BASE_URL=https://api.kkai.win GEMINI_API_KEY=
```

密钥在本机「环境」中以明文显示。仅在个人电脑和可信工作区使用。请勿截图、共享屏幕或把密钥发给客服。

## 4. 在账户页选对「保存」

进入 **设置 → 账户（Accounts）→ Antigravity → 添加账户 → Gemini API 密钥**。

| 看到的内容 | 操作 |
| --- | --- |
| 「粘贴你的 API 密钥」和旁边的「保存」 | **留空**。这里提交的密钥会交给 Google 验证。 |
| 「正在使用环境变量中的 GEMINI_API_KEY」 | 确认看到这行提示后，点**下方单独的「保存」**。 |
| 只有一个「保存」，没有环境变量提示 | 暂停。返回第 3 步检查两项是否都已填好，再重新打开账户页。 |

如果已经显示「新聊天会使用此密钥」，且已确认没有保存过其他密钥，可直接测试。

## 5. 验证第一条消息

新建 **Antigravity 聊天（Chat）**，选择密钥有权限的 Gemini 模型，发送「只回复 OK」。这次测试会按模型正常计费。收到回复后，打开 [使用日志](https://api.kkai.win/usage-logs/common)，核对请求时间、模型和密钥名称，确认请求到达 KKAI。

## 常见问题

- **仍然要求 Google 登录**　确认打开的是新建的 Antigravity 聊天，检查第 4 步的登录方式。终端里的 `agy` 可以有自己的登录配置。
- **模型为空或一直思考**　核对地址、密钥分组、可用模型和余额。完全退出 Orca 后重开新聊天。若仍失败，请提供系统、Orca 和 `agy` 版本、模型名、请求时间和脱敏报错。
- **误把 KKAI 密钥提交到 Google 验证框**　立即在密钥管理页停用旧密钥并换新，更新第 3 步的密钥。
- **如何切回 Google**　结束有关聊天，在「环境」里同时移除这两项，保留其他变量并重启 Orca。确认 KKAI 地址已清除，再恢复原登录方式。
