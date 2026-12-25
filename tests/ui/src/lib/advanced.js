// Helpers for the "Advanced" parts of form sections.
//
// Every create and edit form shows the usual fields of a section first and
// stands everything else in a closed part titled "Advanced" inside that
// section. The part is the element with id "<part id>", its toggle is the
// button inside it, and its open or closed state is remembered per form in
// localStorage under "kubeadp:form-subsections".

/** Toggle button of a collapsible section by its element id. */
function sectionButton(page, id) {
  return page.locator(`section#${id} > button`);
}

/** Content element of a collapsible section by its element id. */
function sectionContent(page, id) {
  return page.locator(`#${id}-content`);
}

/** Open a collapsible section when it is closed. Does nothing when it is open. */
async function openCollapsible(page, id) {
  const button = sectionButton(page, id);
  if ((await button.count()) === 0) {
    throw new Error(`No collapsible section with id "${id}" in the document`);
  }
  if ((await button.first().getAttribute('aria-expanded')) === 'false') {
    await button.first().click();
  }
  await sectionContent(page, id).waitFor({ state: 'visible' });
}

/** Close a collapsible section when it is open. Does nothing when it is closed. */
async function closeCollapsible(page, id) {
  const button = sectionButton(page, id);
  if ((await button.count()) > 0 && (await button.first().getAttribute('aria-expanded')) === 'true') {
    await button.first().click();
  }
  await sectionContent(page, id).waitFor({ state: 'hidden' });
}

/** Whether a collapsible section is open right now. */
async function isCollapsibleOpen(page, id) {
  const button = sectionButton(page, id);
  if ((await button.count()) === 0) return false;
  return (await button.first().getAttribute('aria-expanded')) === 'true';
}

/**
 * Open an "Advanced" part and the sections that contain it.
 *
 * The part is closed at first and only exists in the document once its
 * containing section has been shown, so every closed ancestor in
 * `ancestors` (outermost first) is opened before the part itself. Does
 * nothing when the part is already open.
 *
 * Example: openAdvanced(page, 'section-engine-advanced', ['section-engine'])
 */
async function openAdvanced(page, partId, ancestors = []) {
  for (const id of ancestors) {
    await openCollapsible(page, id);
  }
  await openCollapsible(page, partId);
}

/** The "N Set" badge of an "Advanced" part; absent while nothing is set. */
function advancedBadge(page, partId) {
  return sectionButton(page, partId).locator('span.rounded-full', { hasText: 'Set' });
}

/** Remove the remembered open states of all form sections and parts. */
async function resetFormState(page) {
  await page.evaluate(() => {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith('kubeadp:form-')) {
        localStorage.removeItem(key);
      }
    }
  });
}

module.exports = {
  sectionButton,
  sectionContent,
  openCollapsible,
  closeCollapsible,
  isCollapsibleOpen,
  openAdvanced,
  advancedBadge,
  resetFormState,
};
