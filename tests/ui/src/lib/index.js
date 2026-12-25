// Shared JS helper library for kubeadp Playwright UI tests.
const waits = require('./waits');
const shot = require('./shot');
const advanced = require('./advanced');

module.exports = {
  ...waits,
  ...shot,
  ...advanced,
};
