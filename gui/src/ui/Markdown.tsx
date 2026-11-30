import { Fragment, type ReactNode } from "react";
import { host } from "../api/host";

/** Release notes' Markdown: headings, lists, code, links and emphasis. */
export function Markdown({ text }: { text: string }) {
  const out: ReactNode[] = [];
  const lines = text.replace(/\r/g, "").split("\n");
  let list: string[] = [];
  let code: string[] | undefined;
  let para: string[] = [];
  const flush = () => {
    if (list.length) out.push(<ul key={out.length}>{list.map((l, i) => <li key={i}>{inline(l)}</li>)}</ul>);
    if (para.length) out.push(<p key={out.length}>{inline(para.join(" "))}</p>);
    list = [];
    para = [];
  };
  for (const line of lines) {
    if (line.startsWith("```")) {
      if (code) {
        out.push(<pre key={out.length} className="code">{code.join("\n")}</pre>);
        code = undefined;
      } else {
        flush();
        code = [];
      }
      continue;
    }
    if (code) {
      code.push(line);
      continue;
    }
    const heading = /^(#{1,6})\s+(.*)/.exec(line);
    const item = /^\s*[-*+]\s+(.*)/.exec(line) ?? /^\s*\d+\.\s+(.*)/.exec(line);
    if (heading) {
      flush();
      out.push(heading[1]!.length < 3 ? <h2 key={out.length}>{inline(heading[2]!)}</h2> : <h3 key={out.length}>{inline(heading[2]!)}</h3>);
    } else if (item) {
      if (para.length) flush();
      list.push(item[1]!);
    } else if (!line.trim()) flush();
    else if (list.length && /^\s+/.test(line)) list[list.length - 1] += ` ${line.trim()}`;
    else {
      if (list.length) flush();
      para.push(line.trim());
    }
  }
  flush();
  return <div className="markdown selectable">{out}</div>;
}

function inline(text: string): ReactNode {
  const parts = text.split(/(`[^`]+`|\*\*[^*]+\*\*|\[[^\]]+\]\([^)\s]+\)|https?:\/\/[^\s)]+)/g);
  return parts.map((p, i) => {
    if (p.startsWith("`") && p.length > 2) return <code key={i}>{p.slice(1, -1)}</code>;
    if (p.startsWith("**") && p.length > 4) return <b key={i}>{p.slice(2, -2)}</b>;
    const link = /^\[([^\]]+)\]\(([^)\s]+)\)$/.exec(p);
    const url = link?.[2] ?? (/^https?:\/\//.test(p) ? p : undefined);
    if (url) {
      return (
        <a key={i} href={url} onClick={(e) => (e.preventDefault(), void host.openExternal(url))}>
          {link?.[1] ?? url}
        </a>
      );
    }
    return <Fragment key={i}>{p}</Fragment>;
  });
}
