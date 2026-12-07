import importlib.util
import subprocess
import unittest
from pathlib import Path
from unittest.mock import Mock, call

SCRIPT = Path(__file__).with_name("verify-oci-signature.py")
spec = importlib.util.spec_from_file_location("verify_oci_signature", SCRIPT)
if spec is None or spec.loader is None:
    raise ImportError(f"cannot load {SCRIPT}")
verify_oci = importlib.util.module_from_spec(spec)
spec.loader.exec_module(verify_oci)


class VerifyOCISignatureTests(unittest.TestCase):
    subject = "docker.io/datamitsu/datamitsu@sha256:" + "a" * 64
    identity = "https://github.com/datamitsu/datamitsu/.github/workflows/release.yml@refs/tags/v1.2.3"
    workflow_sha = "b" * 40

    def test_retries_only_missing_signature_then_verifies_exact_subject(self):
        missing = subprocess.CompletedProcess(
            [], 10, "", "Error: no signatures found\n"
        )
        verified = subprocess.CompletedProcess([], 0, "Verified OK\n", "")
        run = Mock(side_effect=[missing, verified])
        sleep = Mock()

        result = verify_oci.verify(
            self.subject,
            self.identity,
            self.workflow_sha,
            run=run,
            sleep=sleep,
        )

        self.assertIs(result, verified)
        self.assertEqual(run.call_count, 2)
        run.assert_called_with(
            [
                "cosign",
                "verify",
                "--certificate-identity",
                self.identity,
                "--certificate-oidc-issuer",
                "https://token.actions.githubusercontent.com",
                "--certificate-github-workflow-sha",
                self.workflow_sha,
                self.subject,
            ],
            capture_output=True,
            text=True,
            timeout=60,
        )
        sleep.assert_called_once_with(5)

    def test_does_not_retry_identity_or_registry_errors(self):
        failure = subprocess.CompletedProcess(
            [], 1, "", "certificate identity mismatch\n"
        )
        run = Mock(return_value=failure)
        sleep = Mock()

        result = verify_oci.verify(
            self.subject,
            self.identity,
            self.workflow_sha,
            run=run,
            sleep=sleep,
        )

        self.assertIs(result, failure)
        run.assert_called_once()
        sleep.assert_not_called()

    def test_returns_last_missing_signature_failure_after_bounded_attempts(self):
        missing = subprocess.CompletedProcess(
            [], 10, "", "Error: no signatures found\n"
        )
        run = Mock(return_value=missing)
        sleep = Mock()

        result = verify_oci.verify(
            self.subject,
            self.identity,
            self.workflow_sha,
            run=run,
            sleep=sleep,
        )

        self.assertIs(result, missing)
        self.assertEqual(run.call_count, verify_oci.ATTEMPTS)
        self.assertEqual(sleep.call_count, verify_oci.ATTEMPTS - 1)

    def test_retries_cosign_timeout_with_unchanged_arguments(self):
        expired = subprocess.TimeoutExpired(["cosign"], 60)
        verified = subprocess.CompletedProcess([], 0, "Verified OK\n", "")
        run = Mock(side_effect=[expired, verified])
        sleep = Mock()

        result = verify_oci.verify(
            self.subject, self.identity, self.workflow_sha, run=run, sleep=sleep
        )

        self.assertIs(result, verified)
        expected = call(
            [
                "cosign",
                "verify",
                "--certificate-identity",
                self.identity,
                "--certificate-oidc-issuer",
                "https://token.actions.githubusercontent.com",
                "--certificate-github-workflow-sha",
                self.workflow_sha,
                self.subject,
            ],
            capture_output=True,
            text=True,
            timeout=60,
        )
        self.assertEqual(run.call_args_list, [expected, expected])
        sleep.assert_called_once_with(5)

    def test_timeout_then_permanent_failure_is_not_retried(self):
        expired = subprocess.TimeoutExpired(["cosign"], 60)
        failure = subprocess.CompletedProcess(
            [], 1, "", "certificate identity mismatch\n"
        )
        run = Mock(side_effect=[expired, failure])
        sleep = Mock()

        result = verify_oci.verify(
            self.subject, self.identity, self.workflow_sha, run=run, sleep=sleep
        )

        self.assertIs(result, failure)
        self.assertEqual(run.call_count, 2)
        sleep.assert_called_once_with(5)

    def test_reports_bounded_failure_when_timeouts_exhaust_attempts(self):
        expired = subprocess.TimeoutExpired(
            ["cosign"], 60, output="partial stdout", stderr="partial stderr"
        )
        run = Mock(side_effect=expired)
        sleep = Mock()

        result = verify_oci.verify(
            self.subject, self.identity, self.workflow_sha, run=run, sleep=sleep
        )

        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(result.stdout, "")
        self.assertIn("timed out", result.stderr)
        self.assertNotIn("partial", result.stderr)
        self.assertLess(len(result.stderr), 200)
        self.assertEqual(run.call_count, verify_oci.ATTEMPTS)
        self.assertEqual(sleep.call_count, verify_oci.ATTEMPTS - 1)


if __name__ == "__main__":
    unittest.main()
