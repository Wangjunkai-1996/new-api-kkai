# 04 · 前端实现与视觉还原

[确认的第三版首页](design/KKAI.html)是首页视觉与行为基准。[我的分组](design/group-status.html)和[个人返还单](design/preview.html?scene=pending)提供状态与交互示例。正式组件沿用当前路由、权限和主题。下文路径以仓库根为准，表中的页面文件均在 `web/default/src/` 下。新增行为为开发提案，数据和权限以 [03 接口](03-api.md) 为准。

## 首页接入

当前 `web/default/src/routes/index.tsx` 渲染 `features/home/index.tsx` 的 Home。分站独立使用 Hero，主站根据 `features/home/hooks/use-home-page-content.ts` 返回值选 URL iframe、隔离 HTML、Markdown 或默认首页。该 hook 会先读按主机分隔的本地缓存。提交静态资源不能证明站点实际配置已选中该文件。

1. 以 `web/default/public/assets/kikai-home.html` 为改动底稿，逐段移植第三版的布局、盾牌、演示、规则和交互。保留当前导航、协议切换、复制回退、容灾演练、创作工作台和页尾。去掉 `.design-stage`、`.local-message`、拦截全部站内链接的监听和相对原型链接。禁止把预览直接覆盖正式页。
2. 仅当主站配置已刷新，解析后的 URL 与当前站同源且路径精确为 `/assets/kikai-home.html` 时，由父页读取 `GET /api/quality/public`。缓存中的首页 URL 不代表已获发布许可。加载中、超时、旧接口、刷新失败、开关关闭均隐藏整个宣传区，保留原有首页布局与功能。默认不创建 WebGL 上下文。用独立根状态约束布局和动画，关闭时移除空网格行、间距和可聚焦控件。开关晚到仍完整播放一次入场，重复收到 true 不重播。避免在等待网络时把已有按钮挪开，先在原有两栏高度差内布局，窄屏优先保持已聚焦元素的滚动位置。
3. 现有 iframe 无 `allow-same-origin`，不扩大 sandbox。复用父页加载与主题、语言同步时机，但单独向匹配的 `iframeRef.current.contentWindow` 发送带类型的公开布尔值。仅隔离框架的不透明目标允许用通配 targetOrigin。接收端校验 `event.source === parent`、主站来源白名单、消息类型及布尔类型。不得从 URL 参数、任意 iframe 消息或本地存储绕开。标签重新激活时刷新。不得携带账户、凭据、组名或返还金额。自定义外站不接入。
4. 盾牌使用页内 `href="#gpt-guarantee"`。保留修饰键的原生行为，普通激活聚焦 `#probe-title`，重置为 10:05 和预计返还，规则折叠。只在 hash 不同时写入历史，沙箱不允许时退回锚点。使用原型中基于布局坐标的窄屏定位，避免滚动入场变换让标题顶到视口边缘。真实「查看我的分组」用用户点击的 `target="_top"` 转到 `/group-status?quality=covered`，保持认证回跳。普通分组入口仍显示所有可见组。
5. 公开演示永远使用固定示例，标明「演示数据」「模拟日结」。独立页面不调用个人查询、入账和通知接口。展示、输入语言采用受控字典与既有语言消息，文本用 textContent。私有 React 页面使用各组件自己的 useTranslation、项目词条与金额格式化工具。

## V3 视觉基线

| 区域 | 移植及复核点 |
| --- | --- |
| 首屏 | 使用 V3 覆盖样式与对应 DOM。最大宽 2260px，左右内边距 clamp(54px,6.3vw,146px)，主列 57∶43，901–1200px 改 55∶45。大屏盾牌位于服务直达上方，左侧三个主操作保留。高度基于内容区 100svh，短屏自然滚动。 |
| 盾牌 | 在 `.promise > .assembly` 内保留 `.gem` 与 `.pledge` 两个相邻元素。透明背景，标题「GPT 降智，额度全退」，说明「仅限保障分组 · 按日自动返还」，青色「查看检测与保障规则」。无蓝色底板、无旧版勾形图标。桌面模型容器宽 clamp(122px,11.6vw,242px)，排版高为宽的 0.83，标题 clamp(20px,1.76vw,36px)。901px 以上且高度不超过 820px 时改用短屏尺寸。 |
| 中小屏 | 900px 及以下按 `matchReadingOrder` 将同一个链接移到介绍与主操作之间，同步键盘顺序。模型宽 clamp(100px,23vw,136px)，480–900px 且高度不超过 830px 时为 108px，370px 及以下为 85px。核对 479/480 按钮换行、537/538 服务列表改列、579/580 平板间距、900/901 主列切换，缩放时不丢焦点。 |
| 检测区 | 在 `#api` 协议示例与容灾演练中间整行放 `.quality.card-3d.reveal-3d`，内部检测与账单约 56∶44。窄屏先检测再账单。保留原稿 CSS 的顺序、窄屏和大字换行处理，代码框可内部滚动。禁止增加单独营销页面或把演示挤进单侧说明栏。 |

### 动效交接

- 移植 V3 的 WebGL 2 渲染函数 `guardian()`、网格曲线、材质着色器、432×432 画布和内嵌静态备用图。保留三维边框、弧面、机器人、轨道前后遮挡与反光。父链接按服务卡的 `heroDeck3DIn` 在 340ms 后入场，时长 850ms。标题、说明和链接分别延迟 500、610、720ms。动画开始前全组隐藏，键盘聚焦立即可见，期间点击不丢失。
- 模型从侧面分层合拢，星轨绕行，机器人眨眼。指针移入后模型前移至约 28px 并跟随两轴，移出复位，文案和点击区域保持稳定。用单个 requestAnimationFrame 调度，保留帧间隔上限与 WebGL 同步栅栏，上一帧未完成时不堆积新绘制。无输入且动画结束、离屏、页面隐藏时停绘。WebGL 不可用、初始化异常或上下文丢失显示同模型静态图，其他脚本与链接照常工作。开关关闭和页面销毁时清理帧、监听器、观察器和 GPU 资源。
- 检测区沿用 `init3DMotion` 的交叉观察、指针光照与倾斜，倾斜系数 2.4，其他卡仍为 8.5。触屏直接点击。减少动态模式关闭空间入场、追踪、平滑滚动和自动特效，保持完成态、焦点和颜色反馈。运行中切换偏好需清除残余变换。
- 按 V3 的 `showGuaranteeExample` 复用六次采样。09:55 普通请求失败但抽测正常，10:00 疑似，10:05 和 10:10 明确降智，10:15 回答含独立 21 判正常，10:20 检测失败。点击、左右键、Home、End 只切证据。示例会员实扣 $1.10，模拟前净支出 $1.10，模拟后 $0.00，可回看。规则按钮维护 aria-expanded，Escape 或收起后焦点返回触发器。

### 还原时逐层对照

以[桌面首屏](design/home.png)、[手机首屏](design/mobile.png)、[桌面检测区](design/desktop-check.png)、[手机检测区](design/mobile-check.png)和[录屏](design/KKAI-3D.mp4)交叉核验。精确数值可直接查交互稿中的选择器和函数。以下是最容易在移植时丢失的细节。

| 层 | 原稿数据 | 实现验收 |
| --- | --- | --- |
| 入口及文案 | 容器透视 1100px。标题、说明、链接分别用 640、600、600ms 展开。标题色 `rgba(235,250,255,.92)`，说明用 `--muted`，链接用 `--cyan` | 保留文字背后局部渐变，背景与原星空连续。点击热区和文字不随模型晃动。 |
| 模型 | 着色器分别处理姿态和眼睛。水平角从约 342ms 起回正，垂直角从约 370ms 起回正。静止时仍保留微侧角。 | 从左、右悬停截图能看到不同侧壁、反射和遮挡。保留 3D 网格，不能把备用图做平面旋转当作正常路径。 |
| 指针 | WebGL 内部姿态变化之外，外层 `.gem` 还根据归一化位置叠加最大约 5.3° 水平、6° 垂直旋转和 28px 抬升 | 仅模型跟随。首次出现、进出热区、快速点击和失焦均能回到正确位置。 |
| 账单 | [当日计入](design/preview.html?scene=active)、[恢复待结](design/preview.html?scene=pending)、[部分到账](design/preview.html?scene=review)、[已到账](design/preview.html) | 部分到账状态分别列已入账和待核对。状态变化不隐藏原扣，返回列表不丢筛选。预览场景切换器仅供审稿。 |

## 控制台开发拆分

| 当前落点 | 增量行为与边界 |
| --- | --- |
| `routes/_authenticated/group-status/index.tsx`、`features/group-status/index.tsx`、`features/group-status/directory.ts`、`features/group-status/components/group-status-toolbar.tsx` | 以 Zod 校验新增 quality 搜索参数。降智保障筛选与健康度、搜索、时间窗独立取交集。计数只用可见组。covered 与当前仍有效的 closing 可匹配，后者标明本次恢复后关闭。off 按抽测配置区分仅检测和未检测，字段缺失不显示已保障。 |
| `features/group-status/types.ts`、`features/group-status/components/group-status-card.tsx`、`features/group-status/components/group-signal-bars.tsx`、`features/group-status/components/cards.css` | 保留第一排普通请求和第二排独立抽测，在第二排标题旁加入小盾牌。将 probe_id 从 candy_check 传至选中条目，保留现有滑块、键盘、文字与原回答。交互按钮放到 role=img 的容器之外。按需查询本人可见的检测凭证和日单入口。原判定、事件状态、个人进度分开。旧点无 ID 仅展示旧证据。轮询更新按稳定 ID 保留选择，不跳到最新红点。 |
| `features/keys/components/api-key-group-combobox.tsx`、`features/keys/components/api-key-group-trigger.tsx`、`features/pricing/components/model-details.tsx` | 复用同一保障标识与授权后的组状态批量数据。仅实体组、匹配 GPT 时显示。自动和自定义只提示按最终计费分组判断。不得从倍率、显示名或健康颜色猜资格，匿名价格页不请求私有分组。 |
| `routes/_authenticated/usage-logs/index.tsx`、`routes/_authenticated/usage-logs/$section.tsx`、`features/usage-logs/index.tsx` | 当前日志入口的 `beforeLoad` 重定向默认分区，未显式传 search。两层都校验并透传 statement_id 或 charge_id，刷新、返回和登录后能恢复。本人普通日志添加保障筛选，切换后查主库 charges 分页，重置页码。原始消费日志、后台他人日志、统计与导出不改含义。 |
| `features/usage-logs/components/common-log-mobile-card.tsx`、`features/usage-logs/components/dialogs/details-dialog.tsx`、`features/usage-logs/components/usage-logs-table.tsx` | 桌面与手机共用状态、金额和详情入口。仅依赖可信 quality_ref，缺少关联时不给虚构金额。日单独立于日志存在，可从通知直接查询。使用对话框或抽屉展示整单汇总、按页明细、检测依据和请求详情，关闭时只删除对应查询参数，恢复原筛选与焦点。 |
| `features/wallet/components/dialogs/billing-history-dialog.tsx`、`features/membership/index.tsx`、`features/requests/` | 用已到账的本人凭证做独立记录或关联入口，不能混入充值订单或修改既有余额计算。原权益失效时两处标明去向，仅钱包发生一次经济入账。工单只带本人请求和凭证引用，禁止带用户正文、令牌或密钥。 |
| `features/system-settings/billing/section-registry.tsx`、`features/system-settings/billing/group-candy-settings.tsx` | 在 group-pricing 保留原抽测配置，另加保障列。展示覆盖型号、试算、阻断原因、生效时刻、关闭待恢复提示。沿用设置权限，管理写入仅平台 Root。新建日结管理分区呈现事件、批次、复核、时间设置。真实与试算分开，操作必须确认对象、原因和预期版本，读取服务端结果后再更新。 |

## 状态、缓存与验收

- 新增 `features/quality/` 集中 DTO、api、query options、状态翻译、共用标识和明细组件。统一 api 实例检查 HTTP 与 success，错误交给 handleServerError。表单用 React Hook Form 和 Zod。管理员提交携带幂等键，同参数重试复用，冲突重新读取，超时先查状态。不能输入任意金额或用乐观更新模拟到账。
- 现有 `features/group-status/api.ts` 的键只有 kkai、group-status、window。扩充租户、用户和权限作用域，保留 now 的 15 秒前台刷新。私密请求的查询键另含资源、ID、筛选、分页。切换身份或退出时取消并清理旧查询，禁止把跨用户旧数据用作占位。后端返回无权时清空旧详情。标读后刷新消息，到账或补退后刷新相关日单、消费、钱包和会员；保障写入成功后刷新设置、分组和选组数据。
- 独立渲染等待实扣、待日结、复核、已到账、未命中及部分到账。未确认金额显示待核对。整单金额取后端汇总，按 quota 单位精确格式化，十进制字符串禁止直接转不安全 Number。预计返还不抵扣净支出，Key 回补单列。原有 ts 秒与新增 UTC 毫秒分开转换，消费日按北京时间。抽测回答纯文本展示并保留 bdi，不注入 HTML。
- 复用 `features/home/custom-home.test.ts`，其现有测试只执行首段脚本且模拟无 Canvas。增加覆盖后续受信脚本的独立测试，实浏览器再验 iframe、复制、首次加载与转动。扩展 `features/group-status/components/group-status-card.test.tsx`、`features/group-status/index.test.tsx`、`features/system-settings/billing/group-candy-settings.test.tsx`，覆盖关闭待恢复、普通红点、无凭证、登录切换和日结不重复。
- 按[验收矩阵](06-acceptance.md)固定字体、DPR 和内容视口。静态核对首屏、检测区、双排条和金额对齐。录屏分别核对首开、左右悬停、移出、快速跳转、减少动态及无 WebGL 路径。只遮蔽随机粒子和动态时间，不能遮蔽盾牌、文字、账单或交互状态。对 320px、200% 缩放、键盘和触屏检查裁切、焦点及辅助说明，保留实际差异与原因再签收。
