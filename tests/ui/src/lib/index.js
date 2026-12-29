// Shared JS helper library for kubeadp Playwright UI tests.
const waits = require('./waits');
const shot = require('./shot');
const collapsible = require('./collapsible');

module.exports = {
  ...waits,
  ...shot,
  ...collapsible,
};
