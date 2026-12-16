"""Exercise the deployment preflight without touching the host service manager."""
from pathlib import Path
import subprocess
import unittest


class LinuxPreflight(unittest.TestCase):
    def test_service_environment_reaches_candidate(self):
        script = (Path(__file__).resolve().parents[1] / "agent.sh").read_text()
        # Run the real preflight block with a simulated systemd EnvironmentFile.
        start = script.index("check_candidate_config() {")
        block = script[start:script.index("\n}", start) + 2]
        self.assertIn("if ! $stage; then check_candidate_config; fi", script)
        harness = r'''
set -eu
stage=false goos=linux service_user=agent user_home=/home/agent cli_path=/bin
candidate=check_candidate config=/state/agent.yaml
unset ANTHROPIC_AUTH_TOKEN
check_candidate() {
  [[ "$*" == "-config /state/agent.yaml -check-config" ]]
  [[ "${ANTHROPIC_AUTH_TOKEN:-}" == fixture ]] || { echo "missing native credentials"; exit 1; }
}
run_agent() { "$@"; }
systemd-run() {
  [[ " $* " == *" --uid=agent "* ]]
  [[ " $* " == *" --property=EnvironmentFile=-/etc/7x-agent/agent.env "* ]]
  while [[ "$1" == --* ]]; do shift; done
  ANTHROPIC_AUTH_TOKEN=fixture "$@"
}
'''
        result = subprocess.run(["bash", "-c", harness + block + "\ncheck_candidate_config"], capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
