"""Black-box staging tests; service-manager acceptance runs on real target systems.
黑盒暂存测试；服务管理器验收在真实目标系统上单独执行。
"""
import hashlib
import json
import os
from pathlib import Path
import platform
import plistlib
import pwd
import subprocess
import tempfile
import unittest

REPO = Path(__file__).resolve().parents[3]
SCRIPT = REPO / 'deploy/agent/agent.sh'

class ServiceTests(unittest.TestCase):
    def run_functions(self, commands, log=''):
        # Exercise the maintenance helpers without touching the host service manager.
        # 只运行维护函数，不操作宿主机服务。
        source = SCRIPT.read_text()
        helpers = source[source.index('run_agent() {'):source.index('\nload_environment\n')]
        return subprocess.run(['bash', '-c', 'set -euo pipefail\ngoos=linux\n' + helpers + '\n' + commands],
                              input=log, capture_output=True, text=True)

    def test_start_failure_preserves_quoted_runtime_and_reason(self):
        error = ('declared runtime "deepseek-agent" (claude_code_agent): '
                 'runtime[claude_code_agent/deepseek-agent] validate_config: invalid_config: '
                 'claude_code_agent requires a local API key')
        lines = [dict(level='ERROR', error='older'), dict(level='ERROR', error=error, detail='unrelated')]
        log = ''.join(json.dumps(line, separators=(',', ':')) + '\n' for line in lines)
        result = self.run_functions('config=/agent.yaml\njournalctl() { cat; }\nexplain_failure\n', log)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('the Agent reports: ' + error + '\n', result.stderr)
        self.assertIn('set api_key for the corresponding runtime in /agent.yaml', result.stderr)
        self.assertNotIn('unrelated', result.stderr)

    def test_linux_check_uses_service_environment_and_propagates_failure(self):
        result = self.run_functions('''
service_user=node user_home=/home/node state=/var/lib/7x-agent cli_path=/custom/bin
candidate=/candidate config=$state/agent.yaml
export ANTHROPIC_AUTH_TOKEN=terminal-only
systemd-run() { printf '%s\\n' "$@"; return 2; }
check_candidate
echo switched
''')
        self.assertEqual(result.returncode, 2, result.stderr)
        args = result.stdout.splitlines()
        for arg in ('--uid=node', '--working-directory=/var/lib/7x-agent', '--setenv=HOME=/home/node',
                    '--setenv=PATH=/custom/bin', '--wait'):
            self.assertIn(arg, args)
        self.assertNotIn('EnvironmentFile=', result.stdout)
        # systemd-run copies a caller variable only when asked (--setenv=NAME or -E NAME),
        # so the service environment is exactly HOME and PATH.
        options = args[:args.index('--')]
        self.assertEqual([a for a in options if a.startswith(('--setenv', '-E'))],
                         ['--setenv=HOME=/home/node', '--setenv=PATH=/custom/bin'])
        self.assertNotIn('ANTHROPIC_AUTH_TOKEN', result.stdout)
        self.assertEqual(args[-4:], ['/candidate', '-config', '/var/lib/7x-agent/agent.yaml', '-check-config'])

class DeploymentTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.build_dir = tempfile.TemporaryDirectory(prefix='aisw-script-build-')
        cls.binary = Path(cls.build_dir.name) / 'agent'
        subprocess.run(['go', 'build', '-ldflags=-X main.version=v0.99.1', '-o', str(cls.binary), './service/aiServeWeaveAgent'], cwd=REPO, check=True)
        cls.goos = 'darwin' if platform.system() == 'Darwin' else 'linux'
        cls.arch = 'arm64' if platform.machine() in ('arm64', 'aarch64') else 'amd64'
    @classmethod
    def tearDownClass(cls):
        cls.build_dir.cleanup()
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix='aisw-deploy space-')
        self.addCleanup(self.tmp.cleanup)
        self.base = Path(self.tmp.name)
        self.root = self.base / 'installed Agent'
        self.ca = self.base / 'ca.crt';self.ca.write_text('fixture-ca')
        self.token = self.base / 'token';self.token.write_text('secret-fixture-token')
        self.manifest = self.base / 'SHA256SUMS.txt'
        self.asset = f'7x-agent_v0.99.1_{self.goos}_{self.arch}'
        self.write_manifest(self.binary)
    def write_manifest(self, binary):
        self.manifest.write_text(f'{hashlib.sha256(binary.read_bytes()).hexdigest()}  {self.asset}\n'+'0'*64+'  unrelated_asset\n')
    def service_binary(self, version):
        digest = hashlib.sha256(self.binary.read_bytes()).hexdigest()
        binary = self.root/'releases'/version/f'code-{digest[:10]}'
        self.assertTrue(binary.samefile(self.root/'bin/7x-agent'))
        return binary
    def run_script(self, action, extra=(), success=True):
        args = ['bash', str(SCRIPT), action, '--stage', '--root', str(self.root), '--user', pwd.getpwuid(os.getuid()).pw_name]
        args += list(extra)
        result = subprocess.run(args, text=True, capture_output=True)
        if success: self.assertEqual(result.returncode, 0, result.stdout+result.stderr)
        else: self.assertNotEqual(result.returncode, 0, result.stdout+result.stderr)
        self.assertNotIn('secret-fixture-token',result.stdout+result.stderr)
        return result
    def install(self, extra=()):
        result = self.run_script('install', ['--version','v0.99.1','--file',str(self.binary),'--checksums',str(self.manifest),'--node-id','node-one','--registry','registry.test:9090','--gateway','gateway.test:9090','--ca-file',str(self.ca),'--token-file',str(self.token),*extra])
        # Stage intentionally leaves YAML initialization to the target executable.
        # 暂存有意把 YAML 初始化留给目标机上的可执行程序。
        (self.root/'state/agent.yaml').write_text('existing configuration')
        return result
    @unittest.skipUnless(platform.system() == 'Darwin', 'macOS LaunchAgent')
    def test_launch_agent_paths(self):
        self.install()
        unit = plistlib.loads((self.root/'7x-agent.plist').read_bytes())
        self.assertEqual(unit['Label'], '7x-agent')
        self.assertEqual(unit['ProgramArguments'], [
            str(self.service_binary('v0.99.1')), '-config', str(self.root/'state/agent.yaml'),
            '-env-file', str(self.root/'environment.json'), '-log-file', str(self.root/'logs/agent.log'),
        ])
    def test_upgrade_verification_failure_preserves_active_version(self):
        self.install()
        entry = self.root/'bin/7x-agent'
        before = entry.resolve()
        self.manifest.write_text('0'*64+f'  {self.asset}\n')
        self.run_script('upgrade',['--version','v0.99.1','--file',str(self.binary),'--checksums',str(self.manifest)],success=False)
        self.assertEqual(entry.resolve(),before)
        self.assertEqual((self.root/'state/agent.yaml').read_text(),'existing configuration')
    def test_upgrade_and_rollback_switch_service_name(self):
        self.install()
        first = self.service_binary('v0.99.1')
        def launch_path():
            if self.goos == 'darwin':
                return Path(plistlib.loads((self.root/'7x-agent.plist').read_bytes())['ProgramArguments'][0])
            unit = (self.root/'7x-agent.service').read_text()
            self.assertNotIn("EnvironmentFile=", unit)
            return Path(unit.split('ExecStart="', 1)[1].split('"', 1)[0])
        self.assertEqual(launch_path(), first)
        # Only staged, never executed. A distinct payload must select a different name.
        other = self.base/'updated'
        other.write_bytes(self.binary.read_bytes() + b'updated')
        self.asset = f'7x-agent_v0.99.2_{self.goos}_{self.arch}'
        self.write_manifest(other)
        self.run_script('upgrade',['--version','v0.99.2','--file',str(other),'--checksums',str(self.manifest)])
        self.assertEqual(launch_path().name, 'code-'+hashlib.sha256(other.read_bytes()).hexdigest()[:10])
        self.assertTrue(launch_path().samefile(self.root/'bin/7x-agent'))
        self.run_script('rollback',['--version','v0.99.1'])
        self.assertEqual(launch_path(), first)
        self.assertTrue(first.samefile(self.root/'bin/7x-agent'))
    def test_repeat_rollback_and_uninstall_preserve_identity(self):
        self.install()
        identity = self.root/'state/identity/node.key';identity.write_text('node-identity')
        args=['--version','v0.99.1','--file',str(self.binary),'--checksums',str(self.manifest)]
        self.run_script('install',args)
        self.run_script('rollback',['--version','v0.99.1'])
        self.service_binary('v0.99.1')
        self.run_script('uninstall')
        self.assertFalse((self.root/'bin/7x-agent').exists())
        self.assertEqual(identity.read_text(),'node-identity')
        self.assertEqual((self.root/'state/agent.yaml').read_text(),'existing configuration')
    def test_wrong_binary_format_is_rejected(self):
        bad=self.base/'wrong.exe';bad.write_bytes(b'MZ-not-a-linux-or-mac-binary')
        self.write_manifest(bad)
        self.run_script('install',['--version','v0.99.1','--file',str(bad),'--checksums',str(self.manifest)],success=False)
        self.assertFalse((self.root/'bin/7x-agent').exists())
    def test_duplicate_manifest_is_rejected(self):
        self.manifest.write_text(self.manifest.read_text()*2)
        self.run_script('install',['--version','v0.99.1','--file',str(self.binary),'--checksums',str(self.manifest)],success=False)
        self.assertFalse((self.root/'bin/7x-agent').exists())
    def test_local_commit_install_and_rollback_preserve_identity(self):
        self.asset = f'7x-agent_763e0a2_{self.goos}_{self.arch}'
        self.write_manifest(self.binary)
        self.run_script('install', ['--version','763e0a2','--file',str(self.binary),'--checksums',str(self.manifest),'--node-id','node-one','--registry','registry.test:9443','--gateway','gateway.test:8443','--ca-file',str(self.ca),'--token-file',str(self.token)])
        (self.root/'state/agent.yaml').write_text('existing configuration')
        identity = self.root/'state/identity/node.key';identity.write_text('node-identity')
        self.run_script('rollback',['--version','763e0a2'])
        self.service_binary('763e0a2')
        self.assertEqual((self.root/'bin/7x-agent').resolve().name,self.asset)
        self.assertEqual(identity.read_text(),'node-identity')
    def test_commit_download_is_rejected_before_network_access(self):
        for name,extra in [('online only',[]),('mixed file and URL',['--file',str(self.binary),'--checksums',str(self.manifest)])]:
            with self.subTest(name=name):
                result = self.run_script('install',['--version','763e0a2','--base-url','https://example.invalid/releases/763e0a2',*extra],success=False)
                self.assertIn('commit versions require --file and --checksums',result.stderr)
                self.assertFalse((self.root/'releases').exists())
    def test_floating_dirty_and_path_versions_are_rejected(self):
        for name,version in [('floating','latest'),('development','dev'),('dirty','763e0a2-dirty'),('path','../763e0a2'),('short commit','763e0a'),('long commit','a'*41)]:
            with self.subTest(name=name):
                result = self.run_script('install',['--version',version,'--file',str(self.binary),'--checksums',str(self.manifest)],success=False)
                self.assertIn('--version must be an exact',result.stderr)
                self.assertFalse((self.root/'releases').exists())
    @unittest.skipUnless(platform.system() == 'Linux', 'the Ubuntu service user only exists on Linux / 服务账户只存在于 Linux')
    def test_root_service_user_is_allowed(self):
        result = self.install(['--user','root'])
        self.assertIn('runs as root',result.stderr)
        self.assertIn('User=root',(self.root/'7x-agent.service').read_text())
        self.assertIn(f'ExecStart="{self.service_binary("v0.99.1")}" -config ',(self.root/'7x-agent.service').read_text())
        # systemd rejects a quoted WorkingDirectory as "not absolute" / systemd 把带引号的 WorkingDirectory 判为非绝对路径
        self.assertIn(f"WorkingDirectory={self.root/'state'}\n",(self.root/'7x-agent.service').read_text())
        self.run_script('upgrade',['--version','v0.99.1','--file',str(self.binary),'--checksums',str(self.manifest),'--user','root'])

if __name__ == '__main__': unittest.main()
