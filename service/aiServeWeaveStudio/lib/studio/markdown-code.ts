/**
 * What a rendered code block needs from its syntax tree: the language named
 * in its fence and its plain text for copying. The node is the hast <pre>
 * react-markdown hands its component, after highlighting has split the code
 * into spans.
 *
 * 渲染代码块所需的、来自语法树的信息：围栏里标注的语言，以及用于复制的纯文本。node 是
 * react-markdown 交给组件的 hast <pre>，此时高亮已把代码拆成若干 span。
 */

/** HastNode is the part of a hast node read here.
 * HastNode 是这里读取的 hast 节点的那部分字段。 */
export interface HastNode {
  type: string;
  tagName?: string;
  value?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
}

function textOf(node: HastNode): string {
  if (node.type === "text") return node.value ?? "";
  return (node.children ?? []).map(textOf).join("");
}

/** codeBlock reads a <pre>'s language ("" when unnamed) and text, without
 * the newline that ends every fenced block.
 * codeBlock 读取 <pre> 的语言（未标注时为 ""）与文本，去掉每个围栏代码块末尾的换行。 */
export function codeBlock(pre: HastNode | undefined): { language: string; text: string } {
  const code = pre?.children?.find((child) => child.type === "element" && child.tagName === "code");
  if (!code) return { language: "", text: pre ? textOf(pre).replace(/\n$/, "") : "" };
  const classes = code.properties?.className;
  const names = Array.isArray(classes) ? classes : typeof classes === "string" ? classes.split(/\s+/) : [];
  const language = names.find((name): name is string => typeof name === "string" && name.startsWith("language-"))?.slice("language-".length) ?? "";
  return { language, text: textOf(code).replace(/\n$/, "") };
}
