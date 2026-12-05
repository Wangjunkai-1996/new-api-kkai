# 图片工作室结果画布实测

Chrome 158 在本地挂载产品的 `ImageCreationResults`，使用实际画布、媒体读取逻辑、中文翻译和样式。夹具提供内存任务、测试身份和本机示例图。录像和对照图分别记录用户看到的结果画布、设计稿与实现的三个显影时刻。[约 6 秒实际组件录像](./reveal.mp4) · [三个时刻的设计与实现](./reveal-comparison.webp)

真实创作页另从 `/image-studio/create` 完整走通。夹具加载仓库的图片工作室访问守卫、创作路由、页面、表单、查询与中文样式，模拟已登录账号和同源接口。1440px 桌面从「生成 1 张图片」提交，收到 202 回执，详情轮询后显影 3.64 秒，再显示作品。390px 下模拟提交直接返回成品，同样触发显影，点击「直接看原图」立即结束。两个尺寸都只创建一次任务，携带原有幂等键。桌面设置栏和手机结果区的「上一张结果」均可打开正确原图。[完整工作台录像](./workbench.mp4) · [完成画面](./workbench.webp)

| 观察项 | 本机结果 |
| --- | --- |
| 从显影开始到原图稳定 | 实测 3.615 秒。约 0.45 秒开始浮现亮部，约 1.70 秒能看清灰阶场景，约 3.50 秒接近最终色彩。完成时原图不透明度为 1，滤镜与遮罩均为 `none`。 |
| 交互与恢复 | 键盘 Enter 直接结束显影。显影中切换失败任务，等待超过原动画时长后仍显示失败。历史结果直接显示；界面开关和系统减少动态在显影中修改都能即时生效。重试与查询触发各自的回调。 |
| 媒体与身份 | 浏览器读到损坏的 WebP 后进入预览错误，恢复有效内容并重新加载后显示原图。显影中撤销身份会移除原图与装饰图层。 |
| 尺寸 | 1440、390、320px 宽度分别验证横幅、方图、竖图。直接查看原图前后画框宽高一致，比例正确，页面无横向溢出。 |

从 `web/default` 运行定向检查。结果组件 22 项、创作页 21 项、提交恢复／错误映射／媒体签名共 26 项通过，合计 69 项。定向 TypeScript 检查读取了 77 个源文件，未报告类型错误。下列 lint 和格式检查均通过。

```sh
bunx --no-install vitest run src/features/image-studio/components/image-creation-results.test.tsx src/features/image-studio/image-create-page.test.tsx
bun run test src/features/image-studio/components/image-creation-results.test.tsx
bun run test src/features/image-studio/components/image-submission-recovery.test.tsx src/features/image-studio/image-generation-error.test.ts src/lib/studio-media.test.tsx
bun check -p tsconfig.app.json src/env.d.ts src/features/image-studio/image-create-page.tsx src/features/image-studio/components/image-creation-results.test.tsx
bun run oxlint -c .oxlintrc.json src/features/image-studio/image-create-page.tsx src/features/image-studio/components/{creation-image.tsx,image-creation-results.tsx,image-creation-results.test.tsx,image-darkroom.tsx,image-light-field.ts}
bunx --no-install oxfmt --check src/features/image-studio/components/{creation-image.tsx,creation-image.css,image-creation-results.tsx,image-creation-results.test.tsx,image-creation-results.css,image-darkroom.tsx,image-darkroom.css,image-light-field.ts} src/features/image-studio/image-create-page.tsx
bun run i18n:sync
git diff --check
```

浏览器录制覆盖真实创作页与结果组件。完整登录、生产生成与计费、Safari/Firefox、真机和读屏器听测尚未验证。手机尺寸使用桌面 Chrome 模拟。页面恢复和乱序响应由现有页面测试覆盖。本次未运行项目全量套件。
