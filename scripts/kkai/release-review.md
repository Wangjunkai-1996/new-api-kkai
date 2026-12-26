# 日常发布计划与证据汇总

正常发布权威入口仍是 `/Users/tokk/Documents/Codex/runbooks/newapi-upgrade-and-deployment.md`。
本页只说明本地辅助工具，不复制服务器事务或批准规则。`release-record.py plan` 和 `report` 仅读取显式指定的
本地文件并输出 JSON/Markdown，不执行 Git、SSH、构建、迁移、切流、回滚或清理，也不写文件。
保存输出时由调用者使用 `umask 077` 和独立路径；不要覆盖已有发布证据。

`backend-doctor` 和 `release-plan` 共用正式发布入口的本地控制器校验。
`pending` 单列已知的 7C 一次性升级，`problems` 列出本地异常，`notes` 提示需现场确认的事项。
任何待升级或异常都须在对应发布前处理。纯前端无需 7C。离线诊断不安装控制器、不改绑定。

## 后端发布离线复核

在应用仓库根目录运行。三个入口只读本机文件，只有 doctor 会额外查询本地 Git。
不连接 Docker、代码托管或生产，不执行上传、切流、恢复或清理。默认输出摘要，
加 `FORMAT=json` 可查看结构化结果。退出 0 仅表示报告生成成功，结论始终待复核。

```bash
make backend-stats
make backend-doctor
make backend-report LIMIT=5
make backend-doctor METADATA="$metadata"
make backend-report METADATA="$metadata" REVIEW="$review_index"
```

- `backend-stats` 默认按最后一次尝试的 UTC 开始时间取最近 20 个版本，包括失败或
  未完成的版本。每版分别取第一条成功构建和第一条成功 stage，统计中位数和最近秩 P90。
  各行单列样本数。阶段耗时来自单调时钟，总耗时用 UTC 起止秒。完整的
  `build-to-stage` 包含间隔和重试，截止首次成功 stage，不含后续灰度及验收。
  上传速率用归档 MiB 除以传输秒数。超过 300 秒仅作提示。失败次数、受影响版本数、
  未结束记录、重复成功和身份冲突单列。阶段失败不证明根因。
- `backend-doctor` 复用发布计划的分支、工作区、控制器 pin、构建锁、磁盘、
  本地工具和 Buildx 配置检查。给出历史失败的排查建议。旧记录无关联回执时保留未知。
  指定精确 metadata 后额外核对 HEAD、产物用途、标签、平台和归档 SHA-256。
  已清理的归档不影响历史报告。生产 schema 兼容性和远端事务仍须按正式手册核对。
- `backend-report` 默认列出版本索引。用 `METADATA` 指定一版，自动关联同目录的
  构建、stage、人工阶段计时和各次 stage 私有回执，核对版本、完整源码 SHA 和归档摘要。
  `REVIEW` 可选，按下文复核索引补充灰度、晋级、错误窗口和清理等正式证据。
  关联文件摘要与已索引证据分开显示。即使计时成功或回执字段匹配，缺少的正式证据仍列为待补。
  结果不明时保留原记录，获授权后按 [恢复说明](release-record.md) 只读核对。

默认扫描 `.local-releases/` 顶层的标准 backend-build、stage 和 manual-check 记录。
可用 `RELEASE_DIR` 指定其他本地目录，用正整数 `LIMIT` 限制版本数。跳过的异常记录数
按筛选版本数之前的扫描范围统计。指定 `METADATA` 时只查该文件所在目录和对应版本。
离线回归命令为 `python3 -B scripts/kkai/backend_review_test.py -v`。

## 一键分析本地提交

在应用仓库根目录运行 `make release-plan`，预览 HEAD 相对第一父提交的差异。初始提交按全树新增处理。
有未提交内容时会警示，范围仍只计算到 HEAD。此入口可以读本地 Git、工具版本和配置，
禁止 Git 自动补取对象，不执行 SSH、Docker 命令、构建、回退或清理。

已掌握两个独立源码基线时，用本地可读的完整 40 位提交 SHA 分别比较。前端格式可选。

```bash
make release-plan FRONTEND_BASE="$frontend_sha" BACKEND_BASE="$backend_sha" FRONTEND_FORMAT=2
make release-plan FRONTEND_BASE="$frontend_sha" BACKEND_BASE="$backend_sha" ROLLBACK_TO="$old_frontend_sha" PLAN_FORMAT=json
```

- 前端差异仅对照前端基线，后端和 schema 对照后端基线。两边都打包的许可证文件分别比较。
  文档、工具和基础设施提示汇总两侧差异。移动文件按删除和新增处理。schema 或未知路径转专用复核。
- 缺任一基线时，该侧使用最近提交预览，`scope` 为 `unknown`，`comparison_scope` 只表达本地差异。
  显式无效的基线会报错退出。不会从历史产物、远端分支或一个组件的 SHA 猜测另一个组件的状态。
- `ROLLBACK_TO` 只模拟整包前端回退，从指定的前端基线（省略时为 HEAD）比较到旧提交。
  留意 `rollback_preview.deleted`、共享导航和受影响功能。保留清单按路径提示学院、工作室、
  钱包及令牌等功能，不能证明功能一定存在或不受影响。选择性恢复页面后仍需定向验收。
- 按涉及的组件检查分支、工作区、树对象、脚本、合约、同级 infra 的 pin 对象、构建锁、
  默认产物盘可用空间、Bun 版本及 Docker / Buildx 本地配置。无完整基线的非文档预览同时检查两侧。
  不启动构建器，不连接守护进程。自定义工具路径、实际容量需求、BuildKit 运行状态、
  平台支持及源码可归档性仍需按正式手册确认。
- 返回 0 表示生成了计划。查看 `preflight.problems`、`flags` 和 `checks`，建议检查不会自动执行。
  JSON 的 `plan` 复用下方的手工计划格式，仅在基线完整、合约可读且范围适用时生成。
  始终为 `planning_only`。本地对比不证明已安装版本、实时数据库兼容性或回滚就绪。

## 1. 先声明范围与独立基线

```bash
python3 scripts/kkai/release-record.py plan \
  --source-sha "$target_source_sha" --scope combined \
  --backend-source-sha "$observed_backend_source_sha" \
  --frontend-source-sha "$observed_frontend_source_sha" \
  --frontend-format 2 --schema-contract "$verified_schema_profile" \
  --workflow '更新令牌页视觉；保留 AI 学院阅读和发布后台' \
  --check '受影响模块的已确认定向测试命令' --format markdown
```

scope 可为 documentation、frontend、backend、combined、infrastructure。source SHA 必须是
完整 40 位；基线和前端格式未知时省略对应参数，工具列为缺项。它不推断线上基线、不认证
调用者填写的事实、不把本地 contract pin 视为已安装版本。两个基线可以不同，不能拿同一
SHA 代替前后端分别观察。`--workflow`、`--check` 可重复，填写描述中不得包含凭据或正文。

仅文档只需差异/链接检查；纯前端 format 2 不需要 schema 参数或后端灰度。后端构建明确
传 `--schema-contract ... --frontend-mode external`。联合更新按 API 兼容性安排顺序；
schema、controller、Edge 变化转专用手册。没有证据时不能默认 bridge。

构建前可通过正式手册的只读 preflight 命令提前查 pin、协议和事务阻断；必须使用本次
已确认身份。plan 仅提示这一步，不代为访问生产。此结果不证明 schema 兼容，stage 仍
执行当时的正式 preflight。检查、快照及参数的来源在真正执行前重新核对。

UI 改版在提交/正式构建前用本地预览检查关键桌面、手机和主题效果，记录影响与保留功能。
选择性恢复页面源码需形成新提交，不能假设整包回退仍包含后来新增的学院等功能。默认
生产业务仍由用户上线后自验，不增加重复用户批准。`check-fork-quality.sh` 是广泛整合检查，
默认也有全量检查和 worktree，不是日常定向验证入口；使用前遵守相应范围及授权规则。

## 2. 保存原始控制证据

stage 自动保存的私有目录及计时记录见 [release-record.md](release-record.md)。其他阶段
继续用正式命令保存输出：candidate API 的 JSON、官方 rollout `status --json`、
`newapi_status.py --json`、promote stdout、批准的错误聚合及操作者复核记录。

report 不把 `passed` 当验收通过，不以本地记录重放生产写操作。一次失败/中断的旧记录
仍会显示待核对；使用精确版本、槽位、rollout ID 调用现有只读恢复入口。前后端分别生成
报告；联合发布不可把一个报告当作两种产物均已验收。

## 3. 创建本地复核索引

以下是索引的起始结构；空 evidence 故意保持缺项。所有 SHA、版本、窗口和坐标必须从本次
精确 metadata、sidecar 和官方命令取得。索引自身是操作者说明，不是受信的生产回执。

```json
{
  "format_version": 1,
  "release_id": "精确 metadata 的 version 或 release_id",
  "source_sha": "精确 metadata 的完整 source_sha",
  "archive_sha256": "精确 metadata 的 archive_sha256",
  "target_slot": "green",
  "rollout_id": "本次官方 rollout ID",
  "workflows": ["本次受影响流程及明确保留功能"],
  "business_testing": "user-owned",
  "attribution": "inconclusive",
  "attribution_evidence": "error-window",
  "cleanup": "unknown",
  "windows": {
    "baseline_start": "2026-08-05T09:55:00Z",
    "baseline_end": "2026-08-05T10:00:00Z",
    "candidate_start": "2026-08-05T10:07:02Z",
    "candidate_end": "2026-08-05T10:12:02Z"
  },
  "evidence": {}
}
```

每个 evidence 项形如：`"stage": {"path": "attempt/stage.stdout", "observed_at":
"2026-08-05T10:00:10Z", "started_at": "2026-08-05T10:00:00Z"}`。这里仅展示字段，
实际时间必须取自本次记录；baseline 晚于 stage 开始会被报告为时间门禁不符。
`path` 必须相对索引所在目录且不能逃逸该目录；文件不能是符号链接、必须非空且不超过
2 MiB。只引用批准的脱敏聚合、控制输出和不含敏感数据的复核说明。

observed_at 是该证据取得的 UTC 秒时间。stage.started_at 使用精确 stage sidecar 中
load-stage 的 started_at；不能用 stage 完成时间代替。stage 前的 baseline 结束时间必须
不晚于这个开始时间。观察窗口最低 300 秒，baseline/candidate 等长且不超过 6 小时；
candidate 在 promote 后，错误聚合在窗口结束至少 60 秒后取得。

后端 evidence 角色：schema、preflight、stage、candidate、candidate-api、canary-10、
canary-50、canary-100、handoff-ready、promote、status-immediate、status-delayed、
error-window、rollback、cleanup。canary 项使用每档至少 120 秒结束后的官方 JSON；
status 项使用即时和延迟官方 JSON。工具校验这些主要回执的身份、顺序和时间；schema、
preflight、handoff、错误归因、回滚组合、清理内容仍由操作者复核，不重复实现控制器。
各档灰度窗口须按顺序且互不重叠，前端 prepare、activate、public-acceptance 的观测时间不能倒序。

format 2 前端 evidence 角色：compatibility、frontend-prepare、frontend-activate、
public-acceptance、rollback、cleanup；不需要 backend windows/slot/rollout。attribution_evidence
改为 public-acceptance。`already-active` 带精确 release ID 时接受；`already-prepared`
没有 release ID，需保留原始带 ID 的 prepared 输出，缺身份时继续标为待核对。
format 1 前端报告明确标为不支持自动汇总，按 runbook 20 人工核对配对及 install 证据。

attribution 可为 unrelated、release-related、inconclusive、unknown，并引用对应角色的
复核证据；它是操作者结论，工具不自动归因。business_testing 为 user-owned 或 agent-assigned，
后者还需 business-acceptance 证据。cleanup 为 completed、protected、deferred、warning、unknown；
protected 表示核对过的受保护保留，不是强制清理。无需真实生产请求来填充统计样本。

## 4. 生成报告

```bash
python3 scripts/kkai/release-record.py report \
  --metadata "$exact_metadata" --review "$review_index" \
  --record "$exact_stage_record" --format markdown
```

`--record` 可重复，必须同时匹配 release/source/archive 身份；有槽位或 rollout 信息时还要
与索引一致。旧记录、空证据、未知字段角色、损坏文件和时间异常不会被当作上线成功。
报告不输出证据正文，只列角色、文件摘要、时间和复核状态。输出 JSON 使用默认格式。

退出 0 只表示报告成功生成；`assessment` 始终为 review_required。`ready_for_operator_review`
只表示工具能检查的缺项/身份/时间没有阻断，不等于发布通过或数据真实性证明。没有索引也能
生成缺项报告，成功计时不能填补原始验收证据。部署回执、验收完整性、业务归属、回滚证据和
清理处置分别展示。执行任何下一步前仍核对官方状态，禁止自动重试 stage/promote/rollback。

## 5. 定向验证

`python3 scripts/kkai/release-plan_test.py -v` 使用独立的临时 Git 夹具验证双基线、默认预览、
回退风险、环境异常及只读边界。

`python3 scripts/kkai/release-review_test.py -v` 使用本地确定性文件夹具，覆盖缺项、错身份、
旧 rollout、窗口/写入保护、前端幂等回执、清理延期、业务归属及离线不写文件；不访问生产。
相关 timing 兼容性使用 `python3 scripts/kkai/release-record_test.py -v` 验证。
