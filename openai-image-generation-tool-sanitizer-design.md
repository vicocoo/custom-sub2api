# OpenAI Responses 生图工具剥离优化设计

日期：2026-05-31

分析起点：`Wei-Shaw/sub2api v0.1.133`

当前实现基线：`vicocoo/custom-sub2api` fork 后的最新 `origin/main`（提交 `f18451e`）

## 背景

在 `v0.1.133` 中，OpenAI 分组新增了 `allow_image_generation`（允许当前分组生图）控制。该开关关闭时，系统会在本地识别生图请求并直接拒绝，HTTP 返回 `403 permission_error`，WebSocket 则以 policy violation 关闭连接。

当前识别逻辑会把 `/v1/responses` 请求中 `tools` 数组包含 `{"type":"image_generation"}` 视为生图意图。问题是：Codex 客户端可能在普通文本对话中也默认携带 `image_generation` 工具声明，即使用户没有实际要求生图。这会导致禁用生图的 OpenAI 分组在普通对话中被误判，出现直接 `403` 或关闭连接。

## 优化前提

- 该优化只针对 OpenAI 平台分组。
- 该优化只在 `allow_image_generation=false` 时生效。
- 当 `allow_image_generation=true` 时，应直接跳过优化逻辑，不剥离、不改写、不影响现有生图能力。
- 该优化只处理 `/v1/responses` 及 Responses WebSocket 的被动工具声明场景。
- 专用图片接口 `/v1/images/generations`、`/v1/images/edits` 仍保持原有拒绝行为。
- 明确生图意图仍保持原有拒绝行为，例如：
  - `model` 为 `gpt-image-*`
  - `tool_choice` 显式选择 `image_generation`
  - 请求使用专用 `/images/*` 接口

## 设计目标

1. 避免 Codex 普通文本对话因被动携带 `image_generation` tool 而被误杀。
2. 保持管理员禁用生图的安全语义：显式生图请求仍然不能通过。
3. 尽量独立实现，减少对上游更新的合并冲突。
4. 同时覆盖普通转发、自动透传、Responses WebSocket 多种路径。
5. 不改变计费、并发控制、模型映射、协议转换等主流程。

## 推荐设计

新增一个独立策略 helper，建议放在类似位置：

```text
backend/internal/service/openai_image_generation_policy.go
```

职责限定为：

> 在 OpenAI 分组禁用生图时，对 `/v1/responses` 请求中的被动 `image_generation` 工具声明进行剥离；对明确生图意图继续返回拒绝结果。

建议不要修改现有 `IsImageGenerationIntent` 语义。该函数当前同时服务权限判断、图片计费、图片并发、输出统计等逻辑，直接改变它的含义容易产生额外副作用。

建议 helper 做成幂等纯函数：同一个请求体重复调用，第二次不应继续产生变化；非法 JSON、非目标端点、允许生图分组都应快速返回原始 body。

建议返回结构携带明确状态，而不是只返回布尔值，例如：

```go
type OpenAIImageGenerationPolicyResult struct {
	Body       []byte
	Changed    bool
	Blocked    bool
	Message    string
	Reason     string
}
```

其中 `Blocked=true` 表示明确生图意图，应沿用现有本地拒绝响应；`Changed=true` 表示仅剥离了被动工具声明，可以继续进入原有请求流程。

## 术语定义

为避免实现时误判，建议在代码和测试里区分两个概念：

- 被动工具声明：请求只是把 `{"type":"image_generation"}` 放在 `tools` 里，没有要求必须调用该工具。此场景可以在禁用生图分组中剥离。
- 明确生图意图：请求已经通过模型、接口或 `tool_choice` 表达了要生图。此场景仍应拒绝。

明确生图意图至少包括：

- `model` 或请求模型为 `gpt-image-*`
- `tool_choice` 直接等于 `"image_generation"`
- `tool_choice.type == "image_generation"`
- `tool_choice.tool.type == "image_generation"`
- `tool_choice.function.name == "image_generation"`
- 专用 `/v1/images/generations`、`/v1/images/edits` 接口

仅 `tools` 包含 `{"type":"image_generation"}` 不再单独构成明确生图意图，而是作为可剥离的被动能力声明处理。

## 行为规则

| 场景 | 期望行为 |
| --- | --- |
| `allow_image_generation=true` | 原样放行，不执行剥离 |
| 非 OpenAI 分组 | 不处理 |
| 非 `/v1/responses` | 不处理 |
| `/v1/responses` 且 `tools` 包含 `{"type":"image_generation"}`，但没有显式选择生图 | 剥离该 tool 后继续请求 |
| 剥离后 `tools` 为空 | 删除 `tools` 字段 |
| 剥离后没有任何工具，但 `tool_choice` 是普通 `auto` 或 `none` | 可删除 `tool_choice`，避免上游因空工具集报错 |
| 剥离后没有任何工具，但 `tool_choice="required"` | 拒绝请求，避免把“必须调用工具”静默降级成普通对话 |
| `model=gpt-image-*` | 保持拒绝 |
| `tool_choice` 显式选择 `image_generation` | 保持拒绝 |
| `/v1/images/generations` 或 `/v1/images/edits` | 保持拒绝 |

## 集成点

为了兼容所有 OpenAI Responses 调用路径，建议在以下位置调用同一个 helper：

1. HTTP `/v1/responses` handler 早期权限判断前
   - 目的：避免普通 HTTP 请求在账号调度前被误判为生图。
   - 必须覆盖 `openai_gateway_handler.go` 中进入 `OpenAIGatewayService.Forward()` 之前的 `IsImageGenerationIntent` 判断；否则 service 层 sanitizer 还没有机会删除被动 `tools`，请求就会先被 403。

2. `OpenAIGatewayService.Forward()` 进入自动透传分支前，或 `forwardOpenAIPassthrough()` 内部早期
   - 目的：覆盖开启“自动透传（仅替换认证）”的 OpenAI 账号。
   - 这里的“覆盖”指覆盖到这条代码路径，不是覆盖配置或改变透传语义。

3. Responses WebSocket 首个 `response.create` 校验前
   - 目的：避免连接在第一帧因被动工具声明被关闭。

4. Responses WebSocket 后续 client-to-upstream 帧过滤处
   - 目的：避免长连接第二轮、第三轮 `response.create` 再次携带 `image_generation` tool 导致关闭连接。

调用顺序建议：

- 先执行该 sanitizer，再执行现有 `IsImageGenerationIntent` 权限判断。
- sanitizer 返回 `Blocked=true` 时，使用现有本地拒绝响应格式。
- sanitizer 返回 `Changed=true` 时，后续所有流程都使用改写后的 body/frame，包括内容审核、模型映射、fast policy、上游转发和 usage 统计。
- `allow_image_generation=true` 时只做一次快速布尔判断并返回，不进入 JSON 改写。

## 自动透传的影响

OpenAI 账号开启“自动透传（仅替换认证）”后，请求会绕过普通 Responses body 改写流程，直接进入 passthrough 转发。因此，如果剥离逻辑只放在普通转发路径，透传账号不会受益，仍可能出现以下问题：

- service 层二次检查时继续识别为生图意图并返回 `403`；
- 或者把 `image_generation` tool 原样透给上游，不符合禁用生图分组的本地策略。

因此该优化必须做成统一 helper，并在普通路径和透传路径都调用。

## WebSocket 长连接行为

未优化前，普通/ctx_pool WS 路径会在每个 `response.create` 解析时重新执行生图意图判断；后续 turn 如果主动生图，会以 policy violation 关闭连接。

WSv2 passthrough 路径当前更容易漏掉后续 turn：首帧在 handler 层会被检查，但后续 client-to-upstream relay 主要套用 fast policy，不应依赖 fast policy 来拦生图。因此本优化需要显式接入 WS passthrough 的后续帧过滤器。

接入后建议行为保持一致：

- 被动 `image_generation` tool：剥离后继续。
- 主动生图意图：写入现有风格错误事件后关闭连接，或沿用当前 close error 行为。
- 非 `response.create` 帧：不处理，避免误改 `response.cancel`、`conversation.item.create`、未来协议新增帧。

## Fast Policy 关系

OpenAI fast policy 当前基于 `service_tier`、账号 scope、模型白名单/回退行为进行 pass/filter/block。它不会理解 `tools`、`tool_choice` 或 `image_generation` 语义。

因此 fast policy 可能偶然因为模型或 `service_tier` 拦住某些请求，但不能作为禁用生图的可靠策略。本优化应独立于 fast policy，并在调用顺序上早于或不晚于 fast policy 的 body/frame 改写。

## 非目标

- 不支持在禁用生图分组中进行任何真实生图。
- 不改变 `/v1/images/*` 接口行为。
- 不改变 `gpt-image-*` 模型的拒绝逻辑。
- 不改变 OpenAI fast policy、模型映射、计费倍率、图片计费统计。
- 不把 `tool_choice=image_generation` 静默降级为普通对话。

## 测试建议

至少覆盖以下测试：

1. `allow_image_generation=false`，普通 `/v1/responses` 请求只携带 `tools:[{"type":"image_generation"}]`，应剥离后继续转发。
2. `allow_image_generation=false`，`model=gpt-image-2`，仍返回 `403`。
3. `allow_image_generation=false`，`tool_choice={"type":"image_generation"}`，仍返回 `403`。
4. `allow_image_generation=false`，`tools` 同时包含普通工具和 `image_generation`，只剥离 `image_generation`，普通工具保留。
5. `allow_image_generation=true`，请求体完全不变。
6. OpenAI 自动透传账号开启时，同样剥离被动 `image_generation` tool。
7. Responses WebSocket 首帧携带被动 `image_generation` tool，不应关闭连接。
8. Responses WebSocket 后续 `response.create` 帧携带被动 `image_generation` tool，也应剥离。
9. Responses WebSocket 后续 `response.create` 帧显式 `tool_choice=image_generation`，应关闭连接。
10. `tool_choice="required"` 且剥离后没有任何工具，应拒绝请求。
11. helper 重复调用应幂等，第二次调用不应继续改变 body。
12. fast policy 配置为空、pass、filter、block 时，生图 sanitizer 的被动剥离和主动拒绝语义不应被改变。

## 合并友好性

为了便于后续跟上游同步，建议控制改动形态：

- 新增独立策略文件承载核心逻辑。
- 现有文件只增加少量调用点；handler 包通过 service 层导出的薄包装调用同一策略，避免复制 JSON 判断逻辑。
- 不改动 `IsImageGenerationIntent` 的现有判断语义。
- 不侵入 OpenAI 协议转换、自动透传构造、WS relay 主流程。
- 测试集中在新增策略 helper 和少量入口集成测试。

这样后续上游更新时，冲突大概率只集中在少数调用点；核心策略逻辑可以较容易保留和重新接入。
