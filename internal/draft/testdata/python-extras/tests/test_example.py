# SPDX-FileCopyrightText: 2026 Ahmed Mughram
# SPDX-License-Identifier: GPL-3.0-only

import idna


def test_a_package_was_installed():
    assert idna.encode("example") == b"example"
