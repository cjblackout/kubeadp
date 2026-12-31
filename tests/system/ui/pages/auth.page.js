'use strict';

class AuthPage {
  constructor(page) {
    this.page = page;
  }

  tokenInput() {
    return this.page.locator('#bearer-token');
  }

  useTokenInsteadButton() {
    return this.page.getByRole('button', { name: 'Sign in with a Kubernetes token', exact: true });
  }

  tokenSubmitButton() {
    return this.page.getByRole('button', { name: 'Sign in', exact: true });
  }

  oidcButton() {
    return this.page.getByRole('button', { name: 'Sign in with SSO', exact: true });
  }

  signOutButton() {
    return this.page.getByRole('button', { name: /sign out|logout/i }).first();
  }

  async signInWithToken(token) {
    const toggle = this.useTokenInsteadButton();
    if (await toggle.isVisible().catch(() => false)) {
      await toggle.click();
    }
    await this.tokenInput().waitFor({ state: 'visible', timeout: 15000 });
    await this.tokenInput().fill(token);
    await this.tokenSubmitButton().click();
  }

  async startOidcLogin() {
    await this.oidcButton().waitFor({ state: 'visible', timeout: 15000 });
    await this.oidcButton().click();
  }

  async fillKeycloakCredentials(username, password) {
    const userField = this.page.locator('#username, input[name="username"]').first();
    const passField = this.page.locator('#password, input[name="password"]').first();
    const submitBtn = this.page.locator('#kc-login, button[type="submit"], input[type="submit"]').first();
    await userField.waitFor({ state: 'visible', timeout: 20000 });
    await userField.fill(username);
    await passField.fill(password);
    await submitBtn.click();
  }

  async signOut() {
    await this.signOutButton().waitFor({ state: 'visible', timeout: 15000 });
    await this.signOutButton().click();
  }
}

module.exports = { AuthPage };
