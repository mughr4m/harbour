// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

module.exports = { testDir: "tests", projects: ["chromium", "firefox", "webkit"].map((name) => ({ name, use: { browserName: name } })) };
