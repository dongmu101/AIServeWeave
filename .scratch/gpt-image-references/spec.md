# GPT Image（codex-image）：尺寸提示与参考图

状态：代码已交付、默认测试通过；真实 Codex 账户未验收（2026-12-05）

## 需求

Studio 生图页选 GPT Image（模型 ID `codex-image`）时，也能设置分辨率、宽高比，并上传参考图像；OpenAI 兼容接口同样开放。

决定（用户已确认）：

- Codex CLI 的 app-server 协议没有任何尺寸参数。分辨率与宽高比**只作为提示词约束**交给模型，界面与文档注明不保证，实际尺寸可能不同。
- 参考图真正实现：Codex `turn/start` 的 `localImage` 输入。
- 入口：Studio 生图页 + OpenAI 兼容接口（`/v1/images/generations` 接受 size 提示，新增 `/v1/images/edits`）。

## 已落地的契约（不要改形状）

### common/runtime

- `ImageRequest.Size string`：空或 `<宽>x<高>`，每边 1–16384（`runtime.ValidImageSize` / `runtime.ParseImageSize`）。是提示，不是契约。
- `ImageRequest.Images []runtime.ImageInput{ContentType, Data}`：参考图，按顺序。`runtime.ValidImageInputs`：至多 `MaxImageInputs`=16 张，合计至多 `MaxImageInputBytes`=24 MiB，每张非空且 `ContentType == runtime.ImageInputType(Data)`（PNG/JPEG/WebP/GIF，按字节判定）。
- `runtime.ImageSizeHint(size) string`：无法选尺寸的后端追加到提示词的英文句子；size 为空返回 ""。
- 新能力 `runtime.CapabilityImageEdit = "image_edit"`：图像模型接受参考图时与 `image_generation` 一起发布。Gateway 只把带参考图的请求派给带 `image_edit` 的实例，所以旧 Agent / geminicli 不会静默丢图。

### 隧道

`ImageGenerateRequest` 新增 `size = 5`、`repeated ImageGenerateInput images = 6`（`content_type`、`data`）。`tunnelwire.MarshalImageRequest/UnmarshalImageRequest` 两侧都用上面的校验。

### flowdef

`ImageConfig.ReferenceImages []string`（JSON `reference_images`），每项是对单张图片的单个引用（同视频节点），至多 `MaxImageReferenceImages`=16。`Size` 对图像模型也允许（作提示）。

## Gateway 契约（主线程实现）

### Studio

- `GET /studio/v1/image-models`：每个模型新增 `"reference_images": true|false`（是否接受参考图，即是否有 `image_edit` 候选）。形如 `{"data":[{"id":"codex-image","name":"GPT Image","reference_images":true}],"default_available":…,"billed":…}`（其余字段不变）。
- `POST /studio/v1/generations` `kind=image`：
  - `params.size` 现在指定 model 时也接受（作提示）。
  - 参考图是名为 `ref_1`…`ref_16` 的 image 输入，与视频完全相同：multipart 分片上传，或 `inputs.ref_N = {run_id, artifact_id}` 复用更早运行的文件。
  - 有参考图但模型不接受（含「部署默认」）：400，`code = "image_reference_unsupported"`，issue 定位 `params.model`。
  - 运行期失败码：`image_reference_unsupported`（模型不再接受参考图）、`image_reference_too_large`（参考图合计超过 24 MiB 或格式不是 PNG/JPEG/WebP/GIF）、`image_missing`（参考图已被清理，与视频相同）。
- 历史：运行的 `draftDefinition` 中 image_generation 节点 config 带 `reference_images`，`run.inputs.ref_N` 为 `{artifact_id, filename}`，与视频相同。

### OpenAI 兼容

- `POST /v1/images/generations`：model 是推理图像模型时，`size` 接受 `auto` 或 `<宽>x<高>`（每边 1–16384），作为提示；格式不对 400 `invalid_request`。其他字段规则不变。
- 新增 `POST /v1/images/edits`（只接受 `multipart/form-data`）：
  - `model`（必填，须是接受参考图的已发布图像模型；没有可用实例按与 generations 相同的 dispatch 错误返回）
  - `prompt`（必填，≤ 32 KiB UTF-8）
  - `image` 或 `image[]`：1–16 个文件，PNG/JPEG/WebP/GIF（按字节判定），合计 ≤ 24 MiB
  - `size`：`auto` 或 `<宽>x<高>`，提示
  - `n` 只能 1；`response_format` 只能 `b64_json`；`quality`、`background` 只接受 `auto`；`mask`、`input_fidelity`、`output_format`、`output_compression`、`moderation`、`partial_images`、`style`、`stream=true` 一律 400 `unsupported_parameter`；`user` 忽略
  - 响应与 generations 相同：`{"created":…, "data":[{"b64_json":"…","revised_prompt":"…"}]}`
  - 请求体上限 25 MiB（24 MiB 图片 + 1 MiB 余量），超出 413/400 `invalid_request`

## 分工

- [x] Agent（codexcli 参考图 + 尺寸提示 + 发布 image_edit；geminicli 尺寸提示）
- [x] Gateway（调度、编排引擎、Studio 接口、OpenAI 接口）— 主线程
- [x] Studio 前端（生图页）
- [x] 文档（apidocs seed + Console i18n）
