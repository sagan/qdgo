export interface TemplateParam {
  name: string;
  type?: string;
  description?: string;
}

/**
 * Parses @param tags from the leading file-scope JSDoc comment of a JS template.
 * Example:
 *   /**
 *    * 4KHDR
 *    * @param {string} password
 *    * @param {string} username
 *    *\/
 */
export function parseTemplateParams(script: string): TemplateParam[] {
  if (!script) return [];
  const trimmed = script.trimStart();
  if (!trimmed.startsWith("/**")) return [];
  const endIdx = trimmed.indexOf("*/");
  if (endIdx < 0) return [];
  const commentBody = trimmed.slice(3, endIdx);

  const params: TemplateParam[] = [];
  const seen = new Set<string>();
  const lines = commentBody.split(/\r?\n/);

  for (const rawLine of lines) {
    const line = rawLine.replace(/^\s*\*?\s?/, "").trim();
    if (!line.startsWith("@param")) continue;

    const rest = line.slice("@param".length).trim();
    if (!rest) continue;

    let type: string | undefined;
    let afterType = rest;
    if (rest.startsWith("{")) {
      const closeBrace = rest.indexOf("}");
      if (closeBrace > 0) {
        type = rest.slice(1, closeBrace).trim() || undefined;
        afterType = rest.slice(closeBrace + 1).trim();
      }
    }

    const match = afterType.match(/^\[?([A-Za-z_$][A-Za-z0-9_$]*)(?:=[^\]]*)?\]?(?:\s+-\s+|\s+)?(.*)$/);
    if (!match) continue;
    const name = match[1];
    const description = match[2]?.trim() || undefined;
    if (!seen.has(name)) {
      seen.add(name);
      params.push({ name, type, description });
    }
  }
  return params;
}

export function parseDotEnv(raw: string): Record<string, string> {
  const out: Record<string, string> = {};
  if (!raw || !raw.trim()) return out;

  const lines = raw.replace(/\r\n/g, "\n").split("\n");
  for (const line of lines) {
    let trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;
    if (trimmed.startsWith("export ") || trimmed.startsWith("export\t")) {
      trimmed = trimmed.slice("export".length).trim();
    }
    const eq = trimmed.indexOf("=");
    if (eq < 0) continue;
    const key = trimmed.slice(0, eq).trim();
    if (!key) continue;

    let valPart = trimmed.slice(eq + 1).trim();
    let val: string;
    if (valPart.length >= 2 && valPart.startsWith("'") && valPart.endsWith("'")) {
      val = valPart.slice(1, -1);
    } else if (valPart.length >= 2 && valPart.startsWith('"') && valPart.endsWith('"')) {
      val = valPart
        .slice(1, -1)
        .replace(/\\n/g, "\n")
        .replace(/\\r/g, "\r")
        .replace(/\\t/g, "\t")
        .replace(/\\"/g, '"')
        .replace(/\\\\/g, "\\");
    } else {
      const hashSpace = valPart.indexOf(" #");
      const hashTab = valPart.indexOf("\t#");
      const cut =
        hashSpace >= 0 && hashTab >= 0
          ? Math.min(hashSpace, hashTab)
          : hashSpace >= 0
            ? hashSpace
            : hashTab;
      if (cut >= 0) {
        valPart = valPart.slice(0, cut);
      }
      val = valPart.trim();
    }
    out[key] = val;
  }
  return out;
}

function formatDotEnvValue(val: string): string {
  if (val === "") return "";
  if (/[\s#"'\n\r\t\\]/.test(val)) {
    const escaped = val
      .replace(/\\/g, "\\\\")
      .replace(/"/g, '\\"')
      .replace(/\n/g, "\\n")
      .replace(/\r/g, "\\r")
      .replace(/\t/g, "\\t");
    return `"${escaped}"`;
  }
  return val;
}

export function updateDotEnvVar(raw: string, key: string, value: string): string {
  const lines = raw ? raw.replace(/\r\n/g, "\n").split("\n") : [];
  const nextLines: string[] = [];
  let replaced = false;

  for (const line of lines) {
    let trimmed = line.trim();
    const isExport = trimmed.startsWith("export ") || trimmed.startsWith("export\t");
    if (isExport) {
      trimmed = trimmed.slice("export".length).trim();
    }
    const eq = trimmed.indexOf("=");
    if (eq >= 0 && !trimmed.startsWith("#")) {
      const lineKey = trimmed.slice(0, eq).trim();
      if (lineKey === key) {
        if (!replaced) {
          replaced = true;
          if (value !== "") {
            nextLines.push(`${key}=${formatDotEnvValue(value)}`);
          }
        }
        continue;
      }
    }
    nextLines.push(line);
  }

  if (!replaced && value !== "") {
    while (nextLines.length > 0 && nextLines[nextLines.length - 1] === "") {
      nextLines.pop();
    }
    nextLines.push(`${key}=${formatDotEnvValue(value)}`);
  }

  return nextLines.join("\n").trim();
}
