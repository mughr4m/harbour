// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

const test = require("node:test");
const assert = require("node:assert");
const isOdd = require("is-odd");

test("a package was installed", () => assert.ok(isOdd(3)));
