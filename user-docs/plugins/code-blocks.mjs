import { select } from "expressive-code/hast";

const languages = new Map([
  ["js", "JavaScript"],
  ["ts", "TypeScript"],
  ["text", "文本"],
  ["plaintext", "文本"],
  ["markdown", "Markdown"],
  ["md", "Markdown"],
]);
const shells = new Set(["sh", "bash", "zsh"]);

// Use `text prompt title="…"` for instructions intended for a coding agent.
// Keep the copy payload, syntax highlighting and feedback owned by Expressive Code.
export default {
  name: "krun documentation blocks",
  hooks: {
    preprocessCode({ codeBlock }) {
      const { language, props, metaOptions } = codeBlock;
      if (props.frame === "none") return;
      const prompt = metaOptions.getBoolean("prompt");
      const terminal = props.frame === "terminal" || shells.has(language);
      const fallback = languages.get(language) ?? (language.toUpperCase() || "文本");
      props.title ??= prompt ? "AI Agent 指令" : terminal ? "终端" : fallback;
      if (prompt || language === "text") props.wrap ??= true;
    },
    postprocessRenderedLine({ codeBlock, line, lineIndex, renderData }) {
      if (!shells.has(codeBlock.language)) return;
      const previousLine = lineIndex > 0 ? codeBlock.getLine(lineIndex - 1)?.text.trimEnd() : undefined;
      if (!/^[^\s#]/.test(line.text) || previousLine?.endsWith("\\")) return;
      renderData.lineAst.properties.className.push("krun-shell-command");
    },
    postprocessRenderedBlock({ codeBlock, renderData }) {
      if (codeBlock.props.frame === "none") return;
      const frame = renderData.blockAst;
      const button = select(".copy button", frame);
      if (!button) return;
      let label = "复制代码";
      if (codeBlock.metaOptions.getBoolean("prompt")) {
        frame.properties.className.push("is-prompt");
        label = "复制指令";
      } else if (frame.properties.className.includes("is-terminal")) {
        label = "复制命令";
      } else if (["text", "plaintext", "markdown", "md", ""].includes(codeBlock.language)) {
        label = "复制文本";
      }
      button.properties.title = label;
      button.children = [{ type: "text", value: label }];
    },
  },
};
