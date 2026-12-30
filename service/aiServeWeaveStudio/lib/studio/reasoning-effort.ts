/**
 * The thinking effort sent with a message, next to its model. The choice is
 * a per-browser preference kept for each model on its own, since not every
 * model takes one; "" leaves the model's own default.
 *
 * 随消息与模型一起发送的思考强度。并非每个模型都接受它，因此按模型分别记住选择，作为单
 * 浏览器偏好保存；"" 即沿用模型默认。
 */

/** REASONING_EFFORTS are the levels offered, lowest first: the ones Claude
 * Code takes, all within the Gateway's reasoning_effort vocabulary.
 * REASONING_EFFORTS 是可选档位，由低到高：即 Claude Code 接受的档位，都在 Gateway 的
 * reasoning_effort 词汇之内。 */
export const REASONING_EFFORTS = ["low", "medium", "high", "xhigh", "max"] as const;

export type ReasoningEffort = (typeof REASONING_EFFORTS)[number];

const LABELS: Record<ReasoningEffort | "", string> = {
  "": "模型默认",
  low: "低",
  medium: "中",
  high: "高",
  xhigh: "很高",
  max: "最高",
};

export function isReasoningEffort(value: unknown): value is ReasoningEffort {
  return REASONING_EFFORTS.some((effort) => effort === value);
}

/** readEffort turns a stored or picked value into an effort, "" when it is not one.
 * readEffort 把已存或所选的值转为思考强度，无法识别时为 ""。 */
export function readEffort(value: unknown): ReasoningEffort | "" {
  return isReasoningEffort(value) ? value : "";
}

export function effortLabel(effort: ReasoningEffort | ""): string {
  return LABELS[effort];
}

/** effortPreferenceKey is where a model's choice is kept in localStorage.
 * effortPreferenceKey 是某个模型的选择在 localStorage 中的键。 */
export function effortPreferenceKey(model: string): string {
  return `aisw-studio:effort:${model}`;
}
