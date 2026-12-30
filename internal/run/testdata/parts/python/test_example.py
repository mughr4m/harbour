# SPDX-FileCopyrightText: 2026 Ahmed Mughram
# SPDX-License-Identifier: GPL-3.0-only

import os

from packaging.version import Version


def test_a_package_was_installed():
    assert Version("2.0") < Version("10.0")


def test_fails_on_request():
    assert not os.environ.get("BROKEN")
