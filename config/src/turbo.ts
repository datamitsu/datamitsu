export function reconcileTurbo(context: config.ConfigContext): string | undefined {
  const source = context.originalContent;
  if (source === undefined) return undefined;

  const value = JSON.parse(source);
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("turbo.json must contain a JSON object");
  }
  const env = value.globalPassThroughEnv;
  if (env !== undefined && (!Array.isArray(env) || env.some((item) => typeof item !== "string"))) {
    throw new Error("turbo.json globalPassThroughEnv must be an array of strings");
  }
  if (env?.includes(datamitsuSourceFarmVarName)) return undefined;

  const entry = JSON.stringify(datamitsuSourceFarmVarName);
  if (env === undefined) {
    const offset = source.indexOf("{") + 1;
    const comma = Object.keys(value).length ? "," : "";
    return (
      source.slice(0, offset) + `"globalPassThroughEnv": [${entry}]${comma}` + source.slice(offset)
    );
  }

  // Locate the root array without rewriting unrelated values.
  const tokens = /"(?:[^"\\]|\\[\s\S])*"|[{}\[\]:,]/g;
  let depth = 0;
  let offset = -1;
  let token: null | RegExpExecArray;
  while ((token = tokens.exec(source)) !== null) {
    if (depth === 1 && token[0][0] === '"' && JSON.parse(token[0]) === "globalPassThroughEnv") {
      const opener = /^\s*:\s*\[/.exec(source.slice(tokens.lastIndex));
      if (opener) offset = tokens.lastIndex + opener[0].length;
    }
    if (token[0] === "{" || token[0] === "[") depth++;
    if (token[0] === "}" || token[0] === "]") depth--;
  }
  return source.slice(0, offset) + entry + (env.length ? ", " : "") + source.slice(offset);
}
