import assert from "node:assert/strict";
import test from "node:test";

import { LOCALES } from "../i18n/locale.ts";
import { LEGAL_ENV, parseLegalEntity } from "../legal/entity.ts";
import { TRUST_LOCALES, trustDocument } from "./documents.ts";
import { TRUST_FLOW_IDS, TRUST_GLANCE_IDS, TRUST_SECTION_IDS, type TrustDocument } from "./types.ts";

const FULL = {
  [LEGAL_ENV.serviceName]: "Weave AI",
  [LEGAL_ENV.company]: "Example Ltd.",
  [LEGAL_ENV.address]: "1 Example Road, Singapore",
  [LEGAL_ENV.email]: "support@example.com",
  [LEGAL_ENV.jurisdiction]: "Singapore",
};

function text(doc: TrustDocument): string {
  return [
    doc.title, doc.headline, doc.summary, doc.flow.heading, doc.flow.note, doc.glance.heading, doc.githubLabel, doc.privacyLabel,
    ...doc.flow.steps.flatMap(s => [s.title, s.body]),
    ...doc.glance.items.flatMap(c => [c.title, c.body]),
    ...doc.sections.flatMap(s => [
      s.heading, ...s.blocks.flat(), ...(s.after ?? []).flat(),
      ...(s.table ? [...s.table.columns, ...s.table.rows.flat()] : []),
    ]),
  ].join("\n");
}

/** shape reduces a document to what must match across languages: ids, list lengths and table sizes.
 *
 * shape 把正文归约为各语言必须一致的部分：标识、列表长度与表格大小。 */
function shape(doc: TrustDocument) {
  const blocks = (bs: readonly (string | readonly string[])[] | undefined) => (bs ?? []).map(b => (typeof b === "string" ? "p" : `ul${b.length}`));
  return {
    flow: doc.flow.steps.map(s => s.id),
    glance: doc.glance.items.map(c => c.id),
    sections: doc.sections.map(s => ({ id: s.id, blocks: blocks(s.blocks), after: blocks(s.after), rows: s.table?.rows.length ?? 0 })),
  };
}

test("every content locale has the same ids, order and structure as English", () => {
  const entity = parseLegalEntity(FULL);
  const english = trustDocument("en-US", entity).document;
  assert.deepEqual(english.flow.steps.map(s => s.id), [...TRUST_FLOW_IDS]);
  assert.deepEqual(english.glance.items.map(c => c.id), [...TRUST_GLANCE_IDS]);
  assert.deepEqual(english.sections.map(s => s.id), [...TRUST_SECTION_IDS]);
  for (const locale of TRUST_LOCALES) {
    assert.deepEqual(shape(trustDocument(locale, entity).document), shape(english), locale);
  }
});

test("the page names the configured service and contact, with no unresolved values", () => {
  const entity = parseLegalEntity(FULL);
  for (const locale of TRUST_LOCALES) {
    const body = text(trustDocument(locale, entity).document);
    assert.ok(body.includes("Weave AI"), locale);
    assert.ok(body.includes("support@example.com"), locale);
    assert.doesNotMatch(body, /undefined|null|\[object|\$\{/, locale);
  }
});

test("languages without their own text fall back to English and say so", () => {
  const entity = parseLegalEntity(FULL);
  for (const locale of LOCALES) {
    const resolved = trustDocument(locale, entity);
    const own = TRUST_LOCALES.includes(locale);
    assert.equal(resolved.fallback, !own, locale);
    assert.equal(resolved.contentLocale, own ? locale : "en-US", locale);
  }
});
