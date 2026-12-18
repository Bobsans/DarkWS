const fs = require("node:fs");
const path = require("node:path");

const languages = { cs: "csharp", ts: "typescript", go: "go" };

// Keep localized SDK notes in Markdown so links and tables are still checked.
function groupNotes(nodes, file) {
  const result = [];
  let group;
  for (const node of nodes) {
    const marker = node.type === "html" && /^<SdkNotes (?:lang="([a-z]+)"|end) \/>$/.exec(node.value.trim());
    if (!marker) {
      (group ? group.children.at(-1).children : result).push(node);
      continue;
    }
    const sdk = marker[1];
    if (!sdk) {
      if (!group || group.children.length < 2) file.fail("Invalid SDK notes", node);
      result.push(group);
      group = undefined;
      continue;
    }
    group ??= { type: "mdxJsxFlowElement", name: "SdkNotes", attributes: [], children: [] };
    if (!Object.values(languages).includes(sdk) ||
        group.children.some(child => child.attributes[0].value === sdk)) {
      file.fail(`Unknown or duplicate SDK: ${sdk}`, node);
    }
    group.children.push({
      type: "mdxJsxFlowElement",
      name: "div",
      attributes: [{ type: "mdxJsxAttribute", name: "data-sdk", value: sdk }],
      children: [],
    });
  }
  if (group) file.fail("Unclosed SDK notes");
  return result;
}

// Expand only the referenced snippets into the page bundle. The .md pages
// stay in CommonMark mode, including tables and literal generic type names.
module.exports = function examples() {
  return (tree, file) => {
    tree.children = tree.children.map(node => {
      if (node.type !== "html" || !node.value.startsWith("<CodeExample")) {
        return node;
      }
      const match = /^<CodeExample name="([a-z0-9-]+(?:\/[a-z0-9-]+)+)" \/>$/.exec(node.value.trim());
      if (!match) file.fail("Invalid CodeExample name", node);
      const directory = path.join(__dirname, "examples", match[1]);
      const variants = [];
      for (const filename of fs.readdirSync(directory).sort()) {
        const [, extension, shell] = /^example\.([a-z]+)(\.sh)?$/.exec(filename) ?? [];
        if (!Object.hasOwn(languages, extension) || variants.some(item => item.sdk === languages[extension])) {
          file.fail(`Unexpected or duplicate example: ${match[1]}/${filename}`, node);
        }
        const code = fs.readFileSync(path.join(directory, filename), "utf8").trimEnd();
        if (!code) file.fail(`Empty example: ${match[1]}/${filename}`, node);
        const sdk = languages[extension];
        variants.push({ sdk, language: shell ? "bash" : sdk, code });
      }
      if (!variants.length) file.fail(`Missing examples: ${match[1]}`, node);
      return {
        type: "mdxJsxFlowElement",
        name: "CodeExample",
        attributes: [
          { type: "mdxJsxAttribute", name: "name", value: match[1] },
          { type: "mdxJsxAttribute", name: "variants", value: JSON.stringify(variants) },
        ],
        children: [],
      };
    });
    tree.children = groupNotes(tree.children, file);
  };
};
