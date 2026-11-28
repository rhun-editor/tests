import unittest

import pytest

from calc import add, greet


def test_add():
    assert add(1, 2) == 3


def test_greet():
    assert greet("rhun") == "Hello, rhun!"


@pytest.mark.parametrize("a,b", [(1, 1), (2, 3)])
def test_add_param(a, b):
    assert add(a, b) == a + b


class TestCalc:
    def test_add_negative(self):
        assert add(-1, -1) == -2

    @pytest.mark.skip(reason="not yet")
    def test_later(self):
        pass


class CalcCase(unittest.TestCase):
    def test_add_zero(self):
        self.assertEqual(add(0, 0), 0)
