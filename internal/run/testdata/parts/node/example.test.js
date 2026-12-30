// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

const test = require("node:test");
const assert = require("node:assert");
test("a package was installed", () => assert.equal(require("ms")("2m"), 120000));
