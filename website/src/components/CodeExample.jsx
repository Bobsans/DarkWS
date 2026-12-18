import React, { useEffect } from "react";
import { useHistory, useLocation } from "@docusaurus/router";
import { useStorageSlot } from "@docusaurus/theme-common";
import useIsBrowser from "@docusaurus/useIsBrowser";
import CodeBlock from "@theme/CodeBlock";
import Tabs from "@theme/Tabs";
import TabItem from "@theme/TabItem";
import styles from "./CodeExample.module.css";

const labels = { csharp: "C#", go: "Go", typescript: "TypeScript" };
const groupId = "darkws-sdk";

// Keep the most recent compatible choice when the preferred SDK is missing
// (e.g. a Go server alongside a TypeScript client), even after navigation.
function SdkTabs({ examples }) {
  const isBrowser = useIsBrowser();
  const history = useHistory();
  const { search } = useLocation();
  const [stored, slot] = useStorageSlot("darkws.sdk-order");
  const [, selection] = useStorageSlot(`docusaurus.tab.${groupId}`);
  const recent = React.useMemo(
    () => stored?.split(",").filter(sdk => Object.hasOwn(labels, sdk)) ?? [],
    [stored],
  );
  const query = new URLSearchParams(search).get("lang");
  const preferred = Object.hasOwn(labels, query) ? query : recent[0];
  const fallback = recent.find(sdk => examples.some(item => item.sdk === sdk)) ?? examples[0].sdk;

  useEffect(() => {
    if (!isBrowser || !Object.hasOwn(labels, query)) return;
    // Docusaurus only writes the group slot on clicks, not on shared links.
    selection.set(query);
    if (recent[0] !== query) {
      slot.set([query, ...recent.filter(sdk => sdk !== query)].join(","));
    }
  }, [isBrowser, query, slot, selection, recent]);

  // Tabs normally ignores a click on the visible tab. Here the user can
  // select that language globally even when it's already visible locally.
  function selectFallback() {
    const params = new URLSearchParams(search);
    params.set("lang", fallback);
    history.replace({ ...history.location, search: params.toString() });
  }

  const usingFallback = preferred && !examples.some(item => item.sdk === preferred);
  return (
    <Tabs
      key={String(isBrowser)}
      className={styles.languages}
      defaultValue={fallback}
      groupId={groupId}
      queryString="lang">
      {examples.map(({ sdk, content }) => (
        <TabItem
          key={sdk}
          value={sdk}
          label={labels[sdk]}
          attributes={usingFallback && sdk === fallback ? { onClick: selectFallback } : undefined}>
          {content}
        </TabItem>
      ))}
    </Tabs>
  );
}

export function SdkNotes({ children }) {
  const examples = React.Children.toArray(children).filter(React.isValidElement)
    .map(content => ({ sdk: content.props["data-sdk"], content }));
  return <SdkTabs examples={examples} />;
}

export default function CodeExample({ name, variants }) {
  const examples = React.useMemo(() => JSON.parse(variants), [variants]);
  if (examples.length === 1) {
    const { sdk, language, code } = examples[0];
    return <CodeBlock title={labels[sdk]} language={language}>{code}</CodeBlock>;
  }
  return (
    <div data-example={name}>
      <SdkTabs examples={examples.map(({ sdk, language, code }) => ({
        sdk, content: <CodeBlock language={language}>{code}</CodeBlock>,
      }))} />
    </div>
  );
}
