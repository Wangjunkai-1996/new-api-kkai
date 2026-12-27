# Skydive 媒体进程和内部租约

用户端使用普通 KKAI Key。NewAPI 负责核价、钱包预留、计时及查账。只有 NewAPI 将服务凭据发往配置的 Sub2API HTTPS 租约入口。客户端无权指定媒体对端、上游账号或账单时长。此功能默认关闭。

## 运行条件

- 先完成独立 skydive-v1 迁移。配置恢复或用户分组后，启动会核验表与回执。启用前确认 writer 已运行带领导租约的恢复任务，结清会话前保留该任务与用户分组。
- NewAPI 需配置 KKAI_SKYDIVE_GROUP、KKAI_SKYDIVE_QUOTA_PER_MINUTE、KKAI_SKYDIVE_RECOVERY=1、KKAI_SKYDIVE_LEASE_URL、KKAI_SKYDIVE_SERVICE_KEY、KKAI_SKYDIVE_PYTHON 和 KKAI_SKYDIVE_WORKER。禁止使用批量额度更新。正式费率须独立批准，不能从测试值推断。服务凭据由受管密钥配置注入，不能随客户端、脚本或镜像分发。
- 仅在有受支持的正式服务接入时配置。Sub2API 需指定 KKAI_SKYDIVE_INTERNAL_KEY_ID，对应独立 OpenAI 分组、AllowLive、skydive 模型权限，使用经批准的单并发非影子 API 账号，显式布尔值 skydive_enabled=true。信令地址由已核验 HTTPS 基址加 /realtime/sd 得到。探测不发送媒体，不证明上游接受会话，不返回账号信息。租约时间含握手，provider_usage 为 unreported 时不得推断成本或记作零费用。
- 生产只允许 realtime.py 作为 worker，使用隔离 Python 3.12 环境和经审核的 SDK。requirements.txt 是本地直接依赖。运行 `python -IBu realtime.py --check` 预检导入、编解码器和会话模板。仅输出 lease-v1 表示本地检查通过。当前标准 NewAPI 镜像并未包含 Python、SDK 或其运行环境，须在制品和接入审查通过后再启用。
- loop_worker.py、exit_worker.py 与 peer.py 仅用于本机模拟，绝不装入生产运行环境。生产应验证 WebSocket 升级、租约响应不缓冲、媒体出口及会话到期关闭。客户端语音为输入，回复由本机朗读。

## 结算

成功就绪后按服务时长计费，单场最长 60 秒。未就绪结束全退，已开始按总毫秒向上取整至秒并按报价结算。进程意外退出时依据服务端已保存的进度回收预留，未保存区间可能少计。通过同一 Key 查询已结回执。查不到记录时不得当作免费，也不得自动重开付费连接。
