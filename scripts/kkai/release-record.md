# 发布计时与安全恢复

日常只读计划、证据汇总及输入格式见 [release-review.md](release-review.md)。
`plan` / `report` 不调用 Git、SSH、构建或生产命令，不写文件；结果不是上线授权。

## 后端发布入口

`make backend-release` 始终离线演练。旧参数 `LIVE=1` 不再选择正式模式。临时目录中的合成产物、模拟控制器和虚拟时钟
走完下列检查，不执行 Git、Docker、SSH、HTTP、真实构建或等待。用
`python3 -B scripts/kkai/backend_release_test.py -v` 检查故障分支，改用
`--benchmark` 计量整个离线 Make 进程，目标低于 2 秒。该数字不包含实际外部命令、
网络、操作人复核和生产观察，不能证明真实上线开销。

正式入口仅适用于已授权、已完成 runbook 21 过渡、前端兼容且保持不动的普通
format 2 后端完整上线。先按 [NewAPI 发布入口](../../AGENTS.md#kkai-manual-production-delivery-mandatory) 和 infra runbook 15 验明范围、定向测试、
源码契约、已安装控制器能力及实时只读数据库证据。旧格式、联合变更、只构建、
只 stage、代理受托生产业务 E2E、迁移和特殊恢复继续走原手册。默认由用户上线后
自验登录业务。封装不安装控制器、不迁移、不更换前端、不操作代码托管。

执行代理先按应用规则处理一次性 7C 升级，再从最终提交取证。首次实战用[计时入口](#首次实战计时)，
将参数作为环境变量导出。已完成首次验证时，在 Mac 的交互终端使用以下命令。

```bash
make backend-release-live SCHEMA_EVIDENCE="$proof" WORKFLOW="$affected"
```

`WORKFLOW` 填写受影响流程。`SCHEMA_EVIDENCE` 指向本次复核过的私有脱敏 JSON。
只记录以下字段，禁止附带连接串、凭据、请求正文或原始日志。

| 字段 | 来源 |
| --- | --- |
| `source_sha`、`schema_contract` | 干净 HEAD 的完整 SHA 和显式选择的 profile。封装从本地源码生成 `source_contract`，旧输入若提供该字段必须逐项一致 |
| `observed_at`、`live_version`、`canonical_digest`、`expansion_receipts` | 官方只读观察 UTC 秒时间、整数版本、带 sha256 前缀的摘要及已完成并验证的扩展名到摘要映射。封装要求构建准备时证据不超过 300 秒 |
| `infra_sha`、`stage_verifies_image` | 本次核实的安装 SHA。只有已确认该版本在 stage 中按不可变镜像 ID 执行 describe-contract 且校验实时数据库，才填 true 并复用这次校验。其他情形按手册在本机核对精确镜像 |
| `backend_version`、`active_slot`、`frontend_format`、`frontend_id` | 本次确认的后端版本、槽位、整数 2 及选中的前端 ID |

本地 Go 工具链和模块缓存须可用。封装按 external 镜像的标签和链接模式运行
`kkai-migrate --describe-contract --dialect postgres --json`，禁用依赖下载。缺少缓存时
停止准备。这一步仅核对源码，实时只读取证和精确镜像校验仍须独立完成。封装复查状态和 pin，
构建前检查前端、数据库契约与回执。原部署脚本在上传前再次校验本次预检摘要。
原产物未尝试 stage 或所有尝试均有完整记录证明在上传前失败时，可显式传
`METADATA="$metadata"` 复用。保留先前尝试，重做预检及归档校验。上传开始后或结果不明时仅核查。
候选经私有隧道检查 API，复核实际前端与 serving、candidate 的兼容性及不可变镜像。

从首次灰度到晋级及内部 finalize，始终传入同一目标版本、槽位和 rollout ID。
控制器须先按手册完成安装、自检和精确 SHA 绑定。构建前用本地 Git 历史确认绑定提交包含
这项改动，历史不全或版本过旧时停止，禁止删参重试。仍须通过已安装控制器的只读预检。
灰度按 10%、50%、100% 顺序各至少 120 秒。各档期间执行代理按 runbook 15
并行检查已有脱敏错误证据和影响范围。边界复查控制器身份、健康和计时后，执行代理
按终端提示录入本档归因与脱敏依据，无需用户再次批准。不得预填或自动应答。
存在候选特有回归、身份漂移或验收失败时停止推进并按手册执行官方回滚，
归因不明时按手册保持并诊断。封装不盲目回滚。100% 通过后只发一次 handoff-ready
和一次 promote，由官方控制器内部 finalize。立即及 300 秒后检查状态，
等日志保护期满 60 秒再收集等长错误窗口并由执行代理复核。

原始记录保存在 `.local-releases/backend-delivery/<version>/`。中断后先看
`make backend-resume METADATA="$metadata"`。已授权远端核对时改用 `make backend-resume-live METADATA="$metadata"`，
调用原只读恢复脚本，使用首次记录的槽位和 rollout ID，不重放写操作。
已返回的 candidate-status 以原回执为准，不因中断重复查询。已确认晋级后的恢复先核对
原始晋级和 finalize 回执，再确认候选及活动灰度均已清空、目标版本和槽位健康、回滚就绪。
坐标不全、失败或结果不明按手册处理，不据此推断晋级失败或重试。

`closeout-required` 只表示技术检查已通过。执行代理继续按手册核对实际路由、
回退组合、清理告警及本地和线上保留集，完成受控清理和复查。以生成的
`review.json` 为起点，另存同目录的复核索引并补齐 rollback 和 cleanup 证据，
用 `make backend-report METADATA="$metadata" REVIEW="$review_index"` 汇总。
未完成清理须单独报告，不能通过重复晋级消除告警。

### 首次实战计时

仅在已授权的首次验证中，按 AGENTS.md 先导出发布参数，再给原始 Make 命令加
`python3 -IB scripts/kkai/release_timing.py` 前缀。只接受 `make frontend-release-live`
和 `make backend-release-live`，保留终端交互和退出结果。计时从启动 Make 前到退出后，
通过私有临时文件复用 `RELEASE_INTERVAL` 的单调时钟数据，不记录 stderr 原文。
技术阶段成功后，在本次发布目录生成权限 0600 的 `timing-draft.json`，不覆盖已有文件。

`total_ns` 减去必需区间并集 `required_union_ns` 得到 `overhead_ns`。启动、checkout、
前端本地复检和中间两次指针复查计入额外耗时。按 `phases` 中相对起止纳秒和 `deducted`
复核各项，分列源码契约生成、网络、观察和归因。严格小于 2 秒才标为 `under_2s`。
缺少关键回执或操作次数不符标为 `incomplete`。失败、计时缺失或超标只记录差距，不重放发布。
草稿始终待复核，须另行完成错误审阅、回退及清理等验收，才可写入正式首次验证记录。

stage 的组合回执同时供预检和 stage 索引引用，晋级直接引用私有 `promote.stdout`。

构建和 stage 入口现在自动在产物目录生成独立的私有 JSON 记录，通过 stderr 输出
`RELEASE_RECORD=/absolute/path/...json`。不改变 artifact、metadata 或控制器协议。

记录包括精确来源、产物摘要/字节数、实际资源参数和各阶段 UTC/耗时/退出码。
耗时使用单调时钟；BuildKit 的编译、缓存及镜像导出暂作为一个整体阶段，不猜测分项耗时或缓存命中率。
每次调用使用单独记录，原子更新、权限 0600，不存储命令参数、正文、凭据或原始输出。
保留小型记录即可；禁止把 sidecar 打进部署产物。

记录初始化失败会在构建/上传前停止；初始化后的计时写入故障只告警，不改写真实命令结果。
`running`、未结束阶段或缺少记录都表示证据不完整，不代表远端操作未发生。
记录的 `passed` 只表示被调用命令退出 0，不等于业务验收或整次上线完成。

stage 另输出 `RELEASE_EVIDENCE=/absolute/path/...evidence.XXXXXX`。每次调用独立保存
preflight、stage、candidate-status 的 stdout/stderr；目录 0700、文件 0600，成功和失败
均保留，未执行阶段的文件为空。sidecar 的 `identity.evidence_directory` 引用同目录下的
证据目录。只保存这些经审查的控制命令输出，不启用 shell trace，不收集原始业务日志或
请求正文。证据创建失败会在远程操作前停止；结果不明仍只查询一次 candidate-status。
不要把证据目录打入产物或作为上传 archive 清理；按发布记录保留。`run` 包装器仍不自动
捕获任意命令输出，promote stdout/stderr 按正式手册另行保存。

## 构建资源

默认 `--resource-profile conservative` 保持现有 2 CPU / 3g。
下一次已授权构建可显式尝试 `--resource-profile balanced`，使用 4 CPU / 4g：

```bash
scripts/kkai/build-manual-release.sh \
  --schema-contract "${verified_schema_profile}" \
  --frontend-mode external --resource-profile balanced
```

这不是当前生产 schema 的选择示例；`verified_schema_profile` 必须先按主手册取得证据。
不为比较档位重复构建同一不可变 release。先记录相近正常发布的缓存冷热、耗时、OOM/交换和桌面响应。
Go 并行度 4、媒体并行度 2 和重型步骤串行保持不变。
资源优先级为 profile 默认值 < `KKAI_BUILDX_CPU_QUOTA`/`KKAI_BUILDX_MEMORY` < 显式参数，
profile 和覆盖参数的顺序不影响结果；`--no-resource-limits` 保留原有命令行顺序语义。
metadata 不记录这些新字段，sidecar 记录最终实际参数。

FFmpeg 官方源码归档按 Dockerfile 中的版本和 SHA-256 缓存在
`${XDG_CACHE_HOME:-$HOME/.cache}/kkai-newapi/ffmpeg/`；每次使用前校验哈希，
缺失或损坏时才重新下载。这个缓存不是发布 `.tar` 产物，常规发布清理不删除它。
`KKAI_FFMPEG_SOURCE_ARCHIVE` 仍可指定已有归档，并同样要求匹配固定哈希。

## 上传实验

以下两个选项默认均为 0，只在已授权 stage 中显式启用并对比实际耗时：

```bash
KKAI_RELEASE_SSH_MULTIPLEX=1 \
  scripts/kkai/deploy-manual-release.sh --stage "${verified_metadata}"
```

连接复用使用每次调用独立的短路径私有 socket，结束后只关闭该连接并清理该目录；
不复用候选 tunnel。SSH/SCP 同用这些选项，不修改 SSH alias 或全局配置。
压缩仅发生在 SSH 传输层，远端仍收到同一个原始 `.tar`，执行原有 SHA 和契约校验。
需要单独试压缩时，改用 `KKAI_RELEASE_SSH_COMPRESSION=1`，不同时设置复用开关，
避免同时改两个变量后无法归因。
结果不明时仍只查询一次 candidate-status，不自动重传或重放 stage。

## 会员暂占恢复模式

完整后端上线或前后端联合上线的授权包含以下临时暂停和原模式恢复，无需再次询问。
用户明确限制优先。仅前端、仅构建、演练或只读检查不改变运行模式。

1. 在发布预检前按基础设施手册 32 执行 `sudo -n kkai-newapi-manual-deploy membership-recovery status`。
   私下记录持久模式、generation、writer 身份和确认结果。已有暂停或未初始化的控制行保持原状。
   恢复中断的发布时沿用原记录，不能把本次暂停当成初始状态。
2. 需要暂停时确认原状态仍一致，再通过同一控制器执行 `membership-recovery set-mode paused`。
   保存暂停后的 generation，要求持久和有效模式均为 paused、已确认且 inflight=false，
   再执行正常预检。保留原 manifest 配置，不用 stage 参数代替运行时暂停。
3. 后端验收通过后，或在切流前取消且已确认原服务安全、无候选和灰度事务时，复查状态及审计。
   仅恢复本次暂停前记录的模式。确认仍是本次暂停的 generation，进程身份匹配已验收版本，
   再执行 `membership-recovery set-mode "$original_mode" --expected-generation "$paused_generation"`。
   按手册 32 核验各进程确认和最终 status，记录恢复结果。原本暂停的保持暂停。
4. 状态不明、generation 漂移、其他操作者介入、回退或故障未解决时，停止自动恢复并报告。
   中断先只读对账，已恢复不重放，不能猜测原模式、绕过锁或直接修改数据库。

已安装支持该配置的控制器后，可在 stage 时明确指定恢复模式：

```bash
scripts/kkai/deploy-manual-release.sh --stage "${verified_metadata}" \
  --membership-billing-recovery-mode observe
```

允许值为 `off`、`observe`、`apply`、`paused`，可与 `--tenant-routing-enabled` 组合，
参数顺序不限。未传时继承当前 active manifest 的模式，历史 manifest 缺字段时按 `off`
处理；客户端不会擅自覆盖。显式空值、无效值和重复参数会在远程调用前拒绝。

客户端将同一模式传给只读 preflight 和 stage。控制器把最终模式写入候选 manifest，
promote 和 abort 不能重新指定模式。非 `off` 模式要求精确 max-v21 运行契约；
`observe`/`apply` 还要求已验证的 canonical v21，`paused` 可在 v20/v21 使用。
stage 不执行 schema 迁移。除上述临时暂停与恢复外，变更模式、账务补偿和迁移仍需独立授权及验收。

## 人工阶段计时

用薄包装器计时现有命令，命令原输出继续显示，但不写入 sidecar：

```bash
python3 scripts/kkai/release-record.py run \
  --metadata "${verified_metadata}" --phase status-immediate \
  -- make -C "${infra_root}" newapi-status
```

可选 phase 包括 `candidate-acceptance`、`canary-10`、`canary-50`、`canary-100`、
`handoff-ready`、`promote`、`status-immediate`、`status-delayed`、`error-window`、
`frontend-prepare`、`frontend-activate`、`public-acceptance`。
对于正式灰度及 promote，补上 `--slot "${target_slot}" --rollout-id "${rollout_id}"`，
二者必须一起提供。由操作者核对这些坐标，包装器不替代控制器身份检查，也不提供发布授权。

不通过脚本自动跳过观察或批准业务结果；检查和证据整理可放在既有等待窗口内。
TERM/INT/HUP 会转发给直接子命令并等待退出；远端事务可能仍已完成，必须先查询官方状态。

## 中断后只读核对

```bash
scripts/kkai/release-resume-status.sh --metadata "${verified_metadata}" \
  --slot "${recorded_target_slot}" --rollout-id "${recorded_rollout_id}"
```

该入口只调用官方 candidate-status 和 rollout status；拒绝不匹配的版本/slot/rollout ID、
路由漂移及异常状态，不上传、不推进、不回滚、不清理。
仅在远端没有 rollout state 时可只提供 metadata 并返回成功；存在当前或历史 state 时，
必须给出本次精确 slot/rollout ID。旧发布的 finalized/rolled_back state 不能冒充本次恢复证据。
没有 candidate 或本地记录成功
都不能推断已经 promote；仍按主手册核对精确产物、当前安装契约、即时/延迟 status、
错误窗口和 rollback ready。完成检查后再按原手册恢复，不盲目重放写操作。

### 首次换下无 WebSocket 排空协议的旧槽

正式切换等待旧版时，在独立终端用手册规定的 sys1 SSH 参数，向
`sudo -n python3 -IB - ROLLOUT_ID VERSION SLOT` 的标准输入提供
`scripts/kkai/legacy_drain_status.py`。三个坐标取自本轮私有 state.json 的
`rollout_id`、`release_id`、`target_slot`。仅读取原控制器已切至新槽且仍在
prepared 阶段的连接数。身份不符、进入回退、换槽完成或已支持新协议时停止采样。
连接数不能证明请求空闲或结算结束。该检查不执行断连，不代替控制器排空和验收。
