import { readFileSync, writeFileSync } from "node:fs";

const source = new URL("../src/runtimes.json", import.meta.url);
const target = new URL("../../datamitsu.config.ts", import.meta.url);
const { go } = JSON.parse(readFileSync(source, "utf8"));
if (!go?.go?.goVersion || !go?.managed?.binaries) {
  throw new Error("Missing managed Go runtime in config/src/runtimes.json");
}
const text = readFileSync(target, "utf8");
const declaration = /^const projectGo = [\s\S]+?^} as const;$/m;
if (!declaration.test(text)) {
  throw new Error("Missing projectGo declaration in datamitsu.config.ts");
}
const literal = JSON.stringify(go, null, 2).replace(/^( +)"([A-Za-z_$][\w$]*)":/gm, "$1$2:");
const formatted = literal.replace(/^( +)(.*[^,{])$/gm, "$1$2,");
writeFileSync(
  target,
  text.replace(declaration, () => `const projectGo = ${formatted} as const;`),
);
