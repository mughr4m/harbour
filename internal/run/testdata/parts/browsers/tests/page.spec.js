// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

const { test, expect } = require("@playwright/test");
test("a page works", async ({ page }) => {
  await page.setContent("<button onclick=\"this.textContent = 'clicked'\">click</button>");
  await page.getByRole("button").click();
  await expect(page.getByRole("button")).toHaveText("clicked");
});
