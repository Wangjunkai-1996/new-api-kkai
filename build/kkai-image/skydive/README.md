# Skydive 媒体运行环境

普通构建保持关闭。需要附带媒体进程时，仅为本次受管构建指定
`KKAI_SKYDIVE_BUILD_INPUTS`，值为仓库外私有目录的绝对路径。
现役槽已有媒体策略且发布时继承该策略的，给 `build-manual-release.sh` 加上
`--require-skydive-media`。此时漏传输入目录会在本地构建前失败。该参数不改变线上准入策略。
实际发布、控制器、数据库和业务启用仍按 [NewAPI 手册入口](../../../AGENTS.md#kkai-manual-production-delivery-mandatory)
及基础设施手册 39 执行。镜像中只有程序和依赖。费率、测试组、用户 Key、
内部凭据和恢复开关均不属于构建输入。

## Mac 本地输入

- 本机 Docker 需缓存 [Dockerfile](../Dockerfile) 中 `SKYDIVE_PYTHON_IMAGE`
  固定的 linux/amd64 清单，使用 Python 3.12.13。构建脚本经本地 Docker
  套接字导出这份 OCI 清单，BuildKit 按摘要加载。缺失时停止。
- 私有目录下的 `skydive/` 使用已有 SDK 0.1.2 的 14 个 Python 源文件，
  `wheels/` 存放固定的 24 个 Linux x64 兼容 wheel。精确文件名和 SHA-256
  见 [SHA256SUMS](SHA256SUMS)。SDK 由操作者单独提供，禁止用同名第三方包替换。
  在向其他环境分发前核实 SDK 和编解码器的使用及分发许可。
- [prepare.sh](prepare.sh) 仅在临时源码快照中工作。它只取清单内的普通文件，
  拒绝符号链接和摘要偏差。[package.sh](package.sh) 在无网阶段再次核验，
  并依据 [直接依赖](../../../scripts/kkai/skydive/requirements.txt) 离线安装。
  修改版本时同步复核依赖树、SDK 兼容性、许可证和清单。不要把输入目录加入版本库。

## 验证

`bash build/kkai-image/test-policy.sh` 检查默认构建、显式选择媒体、额外文件隔离和
错误摘要拒绝。它使用模拟发布工具。实际媒体阶段 `skydive-on` 从 distroless
启动，使用 `10007:10007` 在无网环境执行以下自检。进程只接收
`LANG=C.UTF-8`、`PATH=/usr/bin:/bin` 和 `HOME=/var/empty`，与网关预检保持一致。
数值 UID 无对应主目录时，SDK 需要这个绝对路径解析配置目录，禁止继承宿主配置。

```sh
/usr/local/bin/python3.12 -IBu /opt/kkai/skydive/realtime.py --check
```

这两个绝对路径对应已设置的 `KKAI_SKYDIVE_PYTHON` 和 `KKAI_SKYDIVE_WORKER`。
镜像标签为 `io.kkrich.skydive-worker=lease-v1`。输出应仅为 `lease-v1`，
表示本地 SDK、编解码器和会话模板可加载。网关之间的租约协商独立验证。
另需在实际制品中核验相同运行身份、只读文件系统、媒体出口及受限业务路径。
回环测试用的 peer 和 loop worker 只可从测试目录单独挂载。
