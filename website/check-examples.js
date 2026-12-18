const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const read = (...parts) => fs.readFileSync(path.join(__dirname, ...parts), "utf8");
const files = root => fs.readdirSync(path.join(__dirname, root), { recursive: true })
  .map(file => file.replaceAll("\\", "/"));
const pages = files("docs").filter(file => file.endsWith(".md") && !/^api\/(dotnet|js)\//.test(file));
const used = new Set();
const markers = source => source.match(/^<(?:CodeExample|SdkNotes) .*\/>$/gm) ?? [];

for (const file of pages) {
  const en = read("docs", file);
  const ru = read("i18n/ru/docusaurus-plugin-content-docs/current", file);
  assert.deepEqual(markers(ru), markers(en), `Mismatched examples in ${file}`);
  const target = file === "intro.md" ? "index.html" : file.replace(/\.md$/, ".html");
  for (const [locale, source] of [["", en], ["ru", ru]]) {
    const html = read("build", locale, target);
    const label = `${locale || "en"}/${file}`;
    assert.doesNotMatch(source, /^```(csharp|ts|typescript|go)$/m, label);
    assert.doesNotMatch(html, /<(CodeExample|SdkNotes)\b/i, label);
    const expected = [];
    for (const [, name] of source.matchAll(/<CodeExample name="([^"]+)" \/>/g)) {
      used.add(name);
      if (fs.readdirSync(path.join(__dirname, "examples", name)).length > 1) expected.push(name);
    }
    const actual = Array.from(html.matchAll(/data-example="([^"]+)"/g), match => match[1]);
    assert.deepEqual(actual, expected, label);
    const notes = Array.from(source.matchAll(/<SdkNotes lang="([^"]+)"/g), match => match[1]);
    assert.deepEqual(Array.from(html.matchAll(/data-sdk="([^"]+)"/g), match => match[1]), notes, label);
  }
}

for (const file of files("examples").filter(name => name.includes("/example."))) {
  assert(used.has(path.posix.dirname(file)), `Unused snippet: ${file}`);
}
console.log(`Verified ${pages.length} bilingual pages and ${used.size} shared examples`);
