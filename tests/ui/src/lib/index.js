// Shared JS helper library for kubeadp Playwright UI tests.
const waits = require('./waits');
const shot = require('./shot');

module.exports = {
  ...waits,
  ...shot,
};
