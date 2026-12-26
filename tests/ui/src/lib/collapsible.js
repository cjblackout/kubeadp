// Helpers for the optional sections of the forms. They start closed, carry a
// badge with the number of set values, and remember per form whether they are
// open.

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

/** The "N Set" badge of an optional section; absent while nothing is set. */
function setBadge(page, id) {
  return sectionButton(page, id).locator('span.rounded-full', { hasText: 'Set' });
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
  setBadge,
  resetFormState,
};
