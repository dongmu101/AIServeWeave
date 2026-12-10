"use client";

import * as React from "react";
import ReactMarkdown from "react-markdown";
import rehypeHighlight from "rehype-highlight";
import remarkGfm from "remark-gfm";

import { CopyButton } from "@/components/studio/copy-button";
import { codeBlock, type HastNode } from "@/lib/studio/markdown-code";

/**
 * Markdown renders an assistant answer. Raw HTML in the answer is not
 * rendered (react-markdown's default), and links open in a new tab without
 * an opener, so a reply cannot script or steer this page. Fenced code that
 * names a language is highlighted (highlight.js's common languages, no
 * guessing) and every code block has its language and a copy button.
 *
 * Markdown 渲染助手的回答。回答中的原始 HTML 不渲染（react-markdown 的默认行为），链接在
 * 新标签页打开且不带 opener，因此回复无法在本页执行脚本或操控本页。标注了语言的围栏代码
 * 会高亮（highlight.js 的常用语言，不做猜测），每个代码块都显示语言与复制按钮。
 */
export const Markdown = React.memo(function Markdown({ text }: { text: string }) {
  return (
    <div className="studio-markdown">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        rehypePlugins={[rehypeHighlight]}
        components={{
          a: ({ href, children }) => (
            <a href={href} target="_blank" rel="noopener noreferrer nofollow">
              {children}
            </a>
          ),
          pre: ({ node, children }) => <CodeBlock node={node as HastNode | undefined}>{children}</CodeBlock>,
        }}
      >
        {text}
      </ReactMarkdown>
    </div>
  );
});

function CodeBlock({ node, children }: { node: HastNode | undefined; children: React.ReactNode }) {
  const { language, text } = codeBlock(node);
  return (
    <div className="studio-code">
      <div className="studio-code-header">
        <span className="truncate">{language || "代码"}</span>
        <CopyButton text={text} label="复制" className="shrink-0" />
      </div>
      <pre>{children}</pre>
    </div>
  );
}
