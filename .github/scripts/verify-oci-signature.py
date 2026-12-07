import subprocess
import sys
import time

ATTEMPTS = 12
INTERVAL = 5


def verify(subject, identity, workflow_sha, *, run=subprocess.run, sleep=time.sleep):
    command = [
        "cosign",
        "verify",
        "--certificate-identity",
        identity,
        "--certificate-oidc-issuer",
        "https://token.actions.githubusercontent.com",
        "--certificate-github-workflow-sha",
        workflow_sha,
        subject,
    ]
    for attempt in range(ATTEMPTS):
        try:
            result = run(command, capture_output=True, text=True, timeout=60)
        except subprocess.TimeoutExpired:
            result = subprocess.CompletedProcess(
                command,
                1,
                "",
                f"cosign verify timed out after 60s; {ATTEMPTS} attempts exhausted\n",
            )
        else:
            if result.returncode == 0:
                return result
            if result.returncode != 10 or "no signatures found" not in result.stderr:
                return result
        if attempt + 1 < ATTEMPTS:
            sleep(INTERVAL)
    return result


if __name__ == "__main__":
    if len(sys.argv) != 4:
        sys.exit("usage: verify-oci-signature.py SUBJECT IDENTITY WORKFLOW_SHA")
    result = verify(*sys.argv[1:])
    sys.stdout.write(result.stdout)
    sys.stderr.write(result.stderr)
    sys.exit(result.returncode)
