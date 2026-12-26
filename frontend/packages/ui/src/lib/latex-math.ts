/**
 * LaTeX math delimiter normalisation for the Markdown renderers.
 *
 * remark-math only recognises `$...$` (inline) and `$$...$$` (display). Classic
 * LaTeX documents and many models write display math as `\[ ... \]` and inline
 * math as `\( ... \)`; Markdown then parses the leading backslash as an escape
 * (`\[` -> `[`) and the formula leaks into the transcript as literal text.
 *
 * This helper converts both LaTeX delimiter styles into remark-math input
 * outside of fenced code blocks and inline code:
 *   - `\[ ... \]` -> its own `$$ ... $$` display block (blank lines around it,
 *     so a formula written inline in a sentence still renders as a block);
 *   - `\( ... \)` -> `$ ... $` inline math;
 *   - `$$ ... $$` -> its own display block when `blockifyExistingDisplay` is
 *     set, even when written inline; otherwise left untouched verbatim;
 *   - a standalone bracketed paragraph `[ \boxed{ ... } ]` whose brackets lost
 *     their backslashes -> a display block (only when the content carries a TeX
 *     command and is not a Markdown link/reference).
 * Plain `$...$` stays untouched, and anything inside code is left verbatim.
 */
export interface NormalizeLatexMathOptions {
  /**
   * Rewrite existing `$$ ... $$` into a standalone display block on its own
   * lines. Chat rendering wants this so a display formula written in the middle
   * of a sentence becomes an individual block; Markdown export keeps the body
   * verbatim by leaving it off.
   */
  blockifyExistingDisplay?: boolean;
}

function isBracketedTex(content: string): boolean {
  return (
    /\\[a-zA-Z]+/.test(content) &&
    !content.includes("](") &&
    !/\[[^\]]*\]\(/.test(content)
  );
}

export function normalizeLatexMathDelimiters(
  markdown: string,
  options: NormalizeLatexMathOptions = {},
): string {
  const source = String(markdown ?? "");
  const blockifyExistingDisplay = options.blockifyExistingDisplay === true;
  let out = "";
  let i = 0;
  const n = source.length;

  const appendBlock = (content: string): void => {
    const trimmed = content.trim();
    if (trimmed === "") {
      return;
    }
    if (out.length > 0 && !out.endsWith("\n\n")) {
      out = out.replace(/[ \t]+$/, "");
      if (!out.endsWith("\n")) out += "\n";
      out += "\n";
    }
    out += `$$\n${trimmed}\n$$\n\n`;
  };

  while (i < n) {
    const atLineStart = i === 0 || source[i - 1] === "\n";

    // Fenced code block: copy verbatim until the matching closing fence.
    if (atLineStart) {
      const fenceMatch = source.slice(i).match(/^[ \t]{0,3}(`{3,}|~{3,})[^\n]*\n/);
      if (fenceMatch) {
        const fence = fenceMatch[1];
        const marker = fence[0].repeat(fence.length);
        let j = i + fenceMatch[0].length;
        let end = n;
        while (j < n) {
          const lineEnd = source.indexOf("\n", j);
          const line = lineEnd === -1 ? source.slice(j) : source.slice(j, lineEnd);
          const trimmedLine = line.trim();
          if (
            trimmedLine.startsWith(marker) &&
            trimmedLine.replace(new RegExp(`^[${fence[0]}]+`), "").trim() === ""
          ) {
            end = lineEnd === -1 ? n : lineEnd + 1;
            break;
          }
          if (lineEnd === -1) {
            end = n;
            break;
          }
          j = lineEnd + 1;
        }
        out += source.slice(i, end);
        i = end;
        continue;
      }
    }

    const ch = source[i];

    // Inline code span: copy verbatim.
    if (ch === "`") {
      let ticks = 1;
      while (i + ticks < n && source[i + ticks] === "`") ticks++;
      const marker = "`".repeat(ticks);
      const closeIdx = source.indexOf(marker, i + ticks);
      if (closeIdx !== -1) {
        out += source.slice(i, closeIdx + ticks);
        i = closeIdx + ticks;
        continue;
      }
      out += marker;
      i += ticks;
      continue;
    }

    // Escaped backslash / dollar / backtick: keep the escape pair as written.
    if (ch === "\\") {
      const next = source[i + 1];
      if (next === "\\" || next === "$" || next === "`") {
        out += ch + next;
        i += 2;
        continue;
      }
      if (next === "[") {
        const close = source.indexOf("\\]", i + 2);
        if (close !== -1) {
          appendBlock(source.slice(i + 2, close));
          i = close + 2;
          continue;
        }
      }
      if (next === "(") {
        const close = source.indexOf("\\)", i + 2);
        if (close !== -1) {
          const inline = source.slice(i + 2, close).trim();
          if (inline !== "") {
            out += `$${inline}$`;
          }
          i = close + 2;
          continue;
        }
      }
      out += ch;
      i += 1;
      continue;
    }

    // `$$ ... $$`: either its own display block or untouched verbatim.
    if (ch === "$" && source[i + 1] === "$") {
      const close = source.indexOf("$$", i + 2);
      if (close !== -1) {
        if (blockifyExistingDisplay) {
          appendBlock(source.slice(i + 2, close));
        } else {
          out += source.slice(i, close + 2);
        }
        i = close + 2;
        continue;
      }
    }

    // Standalone `[ \boxed{ ... } ]` paragraph whose backslashes were lost to
    // Markdown escaping. Supports the formula spanning several lines. Only
    // TeX-bearing brackets that are not Markdown links are converted.
    if (atLineStart && ch === "[") {
      const rest = source.slice(i);
      const singleMatch = rest.match(/^[ \t]*\[([^\n]*?)\][ \t]*(?:\n|$)/);
      if (singleMatch && isBracketedTex(singleMatch[1])) {
        appendBlock(singleMatch[1]);
        i += singleMatch[0].length;
        continue;
      }
      if (/^[ \t]*\[/.test(rest)) {
        const lines = rest.split("\n");
        let found = -1;
        let content = "";
        for (let li = 0; li < lines.length && li < 200; li += 1) {
          if (li > 0 && (lines[li] ?? "").trim() === "") {
            break;
          }
          const joined = lines.slice(0, li + 1).join("\n");
          const multiMatch = joined.match(/^[ \t]*\[([\s\S]*?)\][ \t]*$/);
          if (multiMatch) {
            found = li;
            content = multiMatch[1];
            break;
          }
        }
        if (found !== -1 && isBracketedTex(content)) {
          appendBlock(content);
          const consumed = lines.slice(0, found + 1).join("\n");
          i += consumed.length;
          if (source[i] === "\n") i += 1;
          continue;
        }
      }
    }

    out += ch;
    i += 1;
  }

  return out;
}
