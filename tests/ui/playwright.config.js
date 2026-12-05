// @ts-check
const { defineConfig } = require('@playwright/test');

const BASE_URL = process.env.BASE_URL || 'http://localhost:2746';

module.exports = defineConfig({
  testDir: './src',
  timeout: 120000,
  expect: { timeout: 10000 },
  use: {
    baseURL: BASE_URL,
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure',
  },
  projects: [
    { name: 'desktop-light', use: { viewport: { width: 1440, height: 900 }, colorScheme: 'light' } },
    { name: 'desktop-dark',  use: { viewport: { width: 1440, height: 900 }, colorScheme: 'dark' } },
    { name: 'mobile-light',  use: { viewport: { width: 390, height: 844 },  colorScheme: 'light' } },
    { name: 'mobile-dark',   use: { viewport: { width: 390, height: 844 },  colorScheme: 'dark' } },
  ],
});
