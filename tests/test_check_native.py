"""Exercise the native gate with real Go test events."""

from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from scripts import check_native


class NativeChecks(unittest.TestCase):
    def test_required_results(self):
        with TemporaryDirectory() as tmp, patch.object(check_native, "WIRE", Path(tmp)):
            Path(tmp, "go.mod").write_text("module example.org/probe\n\ngo 1.26.0\n")
            Path(tmp, "probe_test.go").write_text('''package probe
import "testing"
func TestPresent(t *testing.T) { t.Run("ok", func(t *testing.T) {}) }
func TestPartial(t *testing.T) { t.Run("absent", func(t *testing.T) { t.Skip() }) }
func TestBroken(t *testing.T)  { t.Fail() }
''')
            with redirect_stdout(StringIO()):
                check_native.check(".", "TestPresent", "TestPresent/ok")
                for name, reason in [
                    ("TestMissing", "missing passes.*TestMissing"),
                    ("TestPresent/missing", "missing passes.*TestPresent/missing"),
                    ("TestPartial", "skipped.*TestPartial/absent"),
                    ("TestBroken", "^1$"),
                ]:
                    with self.subTest(name=name), self.assertRaisesRegex(SystemExit, reason):
                        check_native.check(".", name)
