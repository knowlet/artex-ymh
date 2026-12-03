#!/usr/bin/env python3
"""Execute the deployment scripts with disposable Docker/guard stand-ins."""

import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest


ROOT = Path(__file__).resolve().parents[1]


class DockerUpdateTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        (self.root / "scripts").mkdir()
        (self.root / "bin").mkdir()
        for script in ("update.sh", "install.sh"):
            shutil.copyfile(ROOT / script, self.root / script)
        self.original_env = "POSTGRES_PASSWORD=fixture-only\nARTEX_TAG=custom-existing\n"
        self.original_compose = (
            "services:\n  traefik:\n    image: traefik:v3.7\n"
            "  artex:\n    image: artex-ymh:local\n"
        )
        (self.root / ".env").write_text(self.original_env)
        (self.root / "docker-compose.yml").write_text(self.original_compose)
        self.log = self.root / "calls.jsonl"
        docker = self.root / "bin" / "docker"
        self.net_locks = self.root / "netlocks"
        self.net_locks.mkdir()
        docker.write_text(
            f"#!{sys.executable}\n"
            "import json, os, shutil, sys, time, uuid\n"
            "from pathlib import Path\n"
            "args = sys.argv[1:]\n"
            "\n"
            "def net_root():\n"
            "    daemon = os.environ.get('TEST_DOCKER_ID', 'testdaemon')\n"
            "    root = Path(os.environ['TEST_NET_LOCKS']) / daemon\n"
            "    root.mkdir(parents=True, exist_ok=True)\n"
            "    return root\n"
            "\n"
            "def note_stderr(kind):\n"
            "    path = os.environ.get('TEST_ERR_LOG', '')\n"
            "    if not path:\n"
            "        return\n"
            "    try:\n"
            "        target = os.readlink('/proc/self/fd/2')\n"
            "        mode = oct(os.stat(os.path.dirname(target)).st_mode & 0o777)\n"
            "    except OSError:\n"
            "        target = ''\n"
            "        mode = ''\n"
            "    with open(path, 'a') as log:\n"
            "        log.write(kind + '\\t' + target + '\\t' + mode + '\\n')\n"
            "\n"
            "def artex_image():\n"
            "    sep = os.environ.get('COMPOSE_PATH_SEPARATOR') or ':'\n"
            "    for path in os.environ.get('COMPOSE_FILE', '').split(sep):\n"
            "        if not path or not os.path.isfile(path):\n"
            "            continue\n"
            "        for line in open(path):\n"
            "            text = line.strip()\n"
            "            if text.startswith('image:') and 'artex-ymh:build-' in text:\n"
            "                return text.split(':', 1)[1].strip()\n"
            "    return 'artex-ymh:local'\n"
            "\n"
            "def read_labels(name):\n"
            "    path = net_root() / name / 'labels'\n"
            "    if not path.is_file():\n"
            "        return {}\n"
            "    return json.loads(path.read_text() or '{}')\n"
            "\n"
            "def write_labels(name, labels):\n"
            "    path = net_root() / name\n"
            "    path.mkdir(parents=True, exist_ok=True)\n"
            "    (path / 'labels').write_text(json.dumps(labels))\n"
            "\n"
            "def record(labels):\n"
            "    keys = ['id', 'artex.lock/pid', 'artex.lock/start', 'artex.lock/wall', 'artex.lock/host', 'artex.lock/pidns', 'artex.lock/uid', 'artex.lock/piddir']\n"
            "    return '|'.join(str(labels.get(key, '')) for key in keys)\n"
            "\n"
            "def create_lock(name, labels, kind, running=None):\n"
            "    path = net_root() / name\n"
            "    try:\n"
            "        path.mkdir()\n"
            "    except FileExistsError:\n"
            "        sys.stderr.write('Error response from daemon: Conflict. The container name \"/%s\" is already in use by container \"existing\"\\n' % name)\n"
            "        sys.exit(1)\n"
            "    labels['id'] = labels.get('id') or uuid.uuid4().hex\n"
            "    labels['kind'] = kind\n"
            "    labels['running'] = (kind == 'container') if running is None else running\n"
            "    (path / 'labels').write_text(json.dumps(labels))\n"
            "    sys.stdout.write(labels['id'] + '\\n')\n"
            "    return labels['id']\n"
            "\n"
            "def find_lock(target):\n"
            "    if (net_root() / target).is_dir():\n"
            "        return target\n"
            "    for path in net_root().iterdir():\n"
            "        if path.is_dir() and read_labels(path.name).get('id') == target:\n"
            "            return path.name\n"
            "    return None\n"
            "\n"
            "def inspect_lock(target, fmt):\n"
            "    name = find_lock(target)\n"
            "    if name is None:\n"
            "        sys.exit(1)\n"
            "    labels = read_labels(name)\n"
            "    if 'State.Running' in fmt:\n"
            "        sys.stdout.write('true\\n' if labels.get('running') else 'false\\n')\n"
            "        sys.exit(0)\n"
            "    replace = os.environ.get('TEST_REPLACE_LOCK') == '1' and not name.endswith('reap')\n"
            "    swap_lock = os.environ.get('TEST_SWAP_LOCK') == '1' and not name.endswith('reap')\n"
            "    swap_reaper = os.environ.get('TEST_SWAP_REAPER') == '1' and name.endswith('reap')\n"
            "    if replace or swap_lock or swap_reaper:\n"
            "        mark = net_root() / ('.replaced' if replace else '.swapped-lock' if swap_lock else '.swapped')\n"
            "        if not mark.exists():\n"
            "            old = record(labels)\n"
            "            if replace:\n"
            "                labels['id'] = 'replacement-id'\n"
            "            labels['artex.lock/pid'] = os.environ['TEST_LIVE_PID']\n"
            "            labels['artex.lock/start'] = os.environ['TEST_LIVE_START']\n"
            "            write_labels(name, labels)\n"
            "            mark.write_text('1')\n"
            "            sys.stdout.write(old + '\\n')\n"
            "            sys.exit(0)\n"
            "    sys.stdout.write(record(labels) + '\\n')\n"
            "    sys.exit(0)\n"
            "\n"
            "def remove_lock(target):\n"
            "    with open(net_root() / 'rm.log', 'a') as log:\n"
            "        log.write(target + '\\n')\n"
            "    removed = False\n"
            "    for path in list(net_root().iterdir()):\n"
            "        if path.is_dir() and read_labels(path.name).get('id') == target:\n"
            "            shutil.rmtree(path)\n"
            "            removed = True\n"
            "    if not removed and (net_root() / target).is_dir():\n"
            "        shutil.rmtree(net_root() / target)\n"
            "    sys.exit(0)\n"
            "\n"
            "def compose_inputs():\n"
            "    sep = os.environ.get('COMPOSE_PATH_SEPARATOR') or ':'\n"
            "    def assignment(path, key):\n"
            "        if not path or not os.path.isfile(path):\n"
            "            return ''\n"
            "        for line in open(path):\n"
            "            text = line.strip()\n"
            "            if text.startswith('export '):\n"
            "                text = text[len('export '):].strip()\n"
            "            if text.startswith(key + '='):\n"
            "                return text.split('=', 1)[1].strip().strip('\"').strip(\"'\")\n"
            "        return ''\n"
            "    listed = os.environ.get('COMPOSE_FILE', '')\n"
            "    if not listed:\n"
            "        raw = os.environ.get('COMPOSE_ENV_FILES', '')\n"
            "        for env_file in [part for part in raw.replace(';', sep).split(sep) if part]:\n"
            "            listed = assignment(env_file, 'COMPOSE_FILE')\n"
            "            if listed:\n"
            "                break\n"
            "    if not listed:\n"
            "        listed = assignment('.env', 'COMPOSE_FILE')\n"
            "    paths = []\n"
            "    if listed:\n"
            "        for path in listed.split(sep):\n"
            "            if path and os.path.isfile(path):\n"
            "                paths.append(path)\n"
            "        return paths\n"
            "    for candidate in ('compose.yaml', 'compose.yml', 'docker-compose.yaml', 'docker-compose.yml'):\n"
            "        if os.path.isfile(candidate):\n"
            "            paths.append(os.path.abspath(candidate))\n"
            "            break\n"
            "    for candidate in ('compose.override.yaml', 'compose.override.yml', 'docker-compose.override.yaml', 'docker-compose.override.yml'):\n"
            "        if os.path.isfile(candidate):\n"
            "            paths.append(os.path.abspath(candidate))\n"
            "            break\n"
            "    return paths\n"
            "def resolved_volume_name():\n"
            "    name = ''\n"
            "    for path in compose_inputs():\n"
            "        for line in open(path):\n"
            "            text = line.strip()\n"
            "            if text.startswith('name:'):\n"
            "                name = text.split(':', 1)[1].strip()\n"
            "    return name or 'reviewproject_pgdata'\n"
            "def note_volume(phase):\n"
            "    path = os.environ.get('TEST_VOLUME_LOG', '')\n"
            "    if not path:\n"
            "        return\n"
            "    with open(path, 'a') as log:\n"
            "        log.write(phase + ' ' + resolved_volume_name() + '\\n')\n"
            "def postgres_image():\n"
            "    if os.environ.get('TEST_POSTGRES_LOCAL_BUILD') == '1':\n"
            "        return 'postgres:local-only'\n"
            "    image = os.environ.get('POSTGRES_IMAGE', '')\n"
            "    if not image and Path('.env').is_file():\n"
            "        for line in Path('.env').read_text().splitlines():\n"
            "            line = line.strip()\n"
            "            if not line or line.startswith('#') or '=' not in line:\n"
            "                continue\n"
            "            key, value = line.split('=', 1)\n"
            "            if key.strip() == 'POSTGRES_IMAGE':\n"
            "                image = value.strip().strip('\"').strip(\"'\")\n"
            "                break\n"
            "    return image or 'postgres:16-alpine'\n"
            "def image_present(image):\n"
            "    built = os.environ.get('TEST_IMAGE_LOG', '') + '.built'\n"
            "    if built and os.path.isfile(built) and image in open(built).read().split():\n"
            "        return True\n"
            "    cached = os.environ.get('TEST_CACHED_IMAGES', '')\n"
            "    if cached and image not in cached.split(','):\n"
            "        return False\n"
            "    return True\n"
            "def remember_image(image):\n"
            "    if not image:\n"
            "        return\n"
            "    with open(os.environ['TEST_IMAGE_LOG'] + '.built', 'a') as built:\n"
            "        built.write(image + '\\n')\n"
            "if args[:2] == ['compose', 'config'] and '-o' in args:\n"
            "    dest = args[args.index('-o') + 1]\n"
            "    chunks = []\n"
            "    for path in compose_inputs():\n"
            "        chunks.append(open(path).read())\n"
            "    text = '\\n'.join(chunks)\n"
            "    if not text.strip():\n"
            "        text = 'services: {}\\n'\n"
            "    Path(dest).write_text(text)\n"
            "    note_volume('snapshot')\n"
            "    sys.exit(0)\n"
            "if args[:3] == ['compose', 'config', '--format']:\n"
            "    # Compose: a shell variable wins, otherwise .env, otherwise the\n"
            "    # file default used by this repository. COMPOSE_ENV_FILES can\n"
            "    # select the project files before any image pin is appended.\n"
            "    image = postgres_image()\n"
            "    postgres = {'image': image}\n"
            "    if os.environ.get('TEST_POSTGRES_LOCAL_BUILD') == '1':\n"
            "        postgres['build'] = '.'\n"
            "        postgres['pull_policy'] = 'never'\n"
            "    services = {'postgres': postgres}\n"
            "    for candidate in ('docker-compose.yml', 'compose.yml'):\n"
            "        path = Path(candidate)\n"
            "        if path.is_file() and 'image: traefik' in path.read_text():\n"
            "            services['traefik'] = {'image': 'traefik:v3.7'}\n"
            "    note_volume('config')\n"
            "    sys.stdout.write(json.dumps({'services': services}))\n"
            "    sys.exit(0)\n"
            "if args[:2] == ['image', 'inspect']:\n"
            "    image = ''\n"
            "    fmt = ''\n"
            "    skip_next = False\n"
            "    for arg in args[2:]:\n"
            "        if skip_next:\n"
            "            fmt = arg\n"
            "            skip_next = False\n"
            "            continue\n"
            "        if arg == '--format':\n"
            "            skip_next = True\n"
            "            continue\n"
            "        if arg.startswith('-'):\n"
            "            continue\n"
            "        image = arg\n"
            "    with open(os.environ['TEST_IMAGE_LOG'], 'a') as log:\n"
            "        log.write('inspect ' + image + '\\n')\n"
            "    if not image_present(image):\n"
            "        sys.exit(1)\n"
            "    if '.Id' in fmt:\n"
            "        sys.stdout.write('sha256:testedpostgres\\n')\n"
            "    sys.exit(0)\n"
            "if args[:1] == ['tag']:\n"
            "    with open(os.environ['TEST_TAG_LOG'], 'a') as log:\n"
            "        log.write(' '.join(args) + '\\n')\n"
            "    sys.exit(0)\n"
            "if args[:1] == ['pull']:\n"
            "    image = args[-1]\n"
            "    with open(os.environ['TEST_IMAGE_LOG'], 'a') as log:\n"
            "        log.write('pull ' + image + '\\n')\n"
            "    if os.environ.get('TEST_PULL_FAIL') == '1':\n"
            "        sys.exit(1)\n"
            "    sys.exit(0)\n"
            "def lock_args(argv):\n"
            "    labels = {}\n"
            "    name = None\n"
            "    i = 1\n"
            "    while i < len(argv):\n"
            "        if argv[i] == '--name':\n"
            "            name = argv[i + 1]\n"
            "            i += 2\n"
            "            continue\n"
            "        if argv[i] == '--label':\n"
            "            key, value = argv[i + 1].split('=', 1)\n"
            "            labels[key] = value\n"
            "            i += 2\n"
            "            continue\n"
            "        i += 1\n"
            "    return name, labels\n"
            "if args[:1] == ['create']:\n"
            "    note_stderr('create')\n"
            "    name, labels = lock_args(args)\n"
            "    create_lock(name, labels, 'container', running=False)\n"
            "    sys.exit(0)\n"
            "if args[:1] == ['start']:\n"
            "    note_stderr('start')\n"
            "    target = find_lock(args[-1])\n"
            "    if target is None:\n"
            "        sys.stderr.write('No such container: %s\\n' % args[-1])\n"
            "        sys.exit(1)\n"
            "    if os.environ.get('TEST_START_FAIL') == '1':\n"
            "        sys.stderr.write('Error response from daemon: failed to create shim task: OCI runtime create failed: executable file not found in $PATH: sleep\\n')\n"
            "        sys.exit(127)\n"
            "    labels = read_labels(target)\n"
            "    labels['running'] = True\n"
            "    write_labels(target, labels)\n"
            "    sys.exit(0)\n"
            "if args[:1] == ['run']:\n"
            "    name, labels = lock_args(args)\n"
            "    create_lock(name, labels, 'container', running=os.environ.get('TEST_START_FAIL') != '1')\n"
            "    if os.environ.get('TEST_START_FAIL') == '1':\n"
            "        sys.stderr.write('Error response from daemon: failed to create shim task: OCI runtime create failed: executable file not found in $PATH: sleep\\n')\n"
            "        sys.exit(127)\n"
            "    sys.exit(0)\n"
            "if args[:2] == ['network', 'create']:\n"
            "    create_lock(args[-1], {}, 'network')\n"
            "    sys.exit(0)\n"
            "if args[:2] == ['network', 'prune']:\n"
            "    for path in list(net_root().iterdir()):\n"
            "        if path.is_dir() and read_labels(path.name).get('kind') == 'network':\n"
            "            shutil.rmtree(path)\n"
            "    sys.exit(0)\n"
            "if args[:2] == ['container', 'prune']:\n"
            "    for path in list(net_root().iterdir()):\n"
            "        if path.is_dir() and not read_labels(path.name).get('running'):\n"
            "            shutil.rmtree(path)\n"
            "    sys.exit(0)\n"
            "if args[:2] == ['container', 'inspect'] or args[:1] == ['inspect']:\n"
            "    inspect_lock(args[-1], args[args.index('-f') + 1] if '-f' in args else '')\n"
            "if args[:1] == ['rm']:\n"
            "    remove_lock(args[-1])\n"
            "\n"
            "if os.environ.get('TEST_COMPOSE_LOG') and args[:1] == ['compose']:\n"
            "    sep = os.environ.get('COMPOSE_PATH_SEPARATOR') or ':'\n"
            "    pieces = []\n"
            "    for path in os.environ.get('COMPOSE_FILE', '').split(sep):\n"
            "        if path and os.path.isfile(path):\n"
            "            pieces.append(open(path).read())\n"
            "    with open(os.environ['TEST_COMPOSE_LOG'], 'a') as log:\n"
            "        log.write('---\\n' + '\\n'.join(pieces) + '\\n')\n"
            "if os.environ.get('TEST_BUILD_TAG_LOG') and args[:1] == ['compose'] and ('build' in args or 'artex' in args):\n"
            "    phase = 'build' if 'build' in args else 'up'\n"
            "    with open(os.environ['TEST_BUILD_TAG_LOG'], 'a') as log:\n"
            "        log.write(phase + ' ' + artex_image() + '\\n')\n"
            "with open(os.environ['TEST_CALLS'], 'a') as log:\n"
            "    log.write(json.dumps(args) + '\\n')\n"
            "if args == ['info', '--format', '{{.ID}}']:\n"
            "    sys.stdout.write(os.environ.get('TEST_DOCKER_ID', 'testdaemon') + '\\n')\n"
            "failure = os.environ.get('TEST_DOCKER_FAIL', '')\n"
            "if failure and args == json.loads(failure):\n"
            "    sys.exit(1)\n"
            "hold = os.environ.get('TEST_HOLD_BUILD', '')\n"
            "if hold and args == ['compose', 'build', 'artex']:\n"
            "    import fcntl\n"
            "    path = os.environ['TEST_CRITICAL']\n"
            "    def adjust(delta):\n"
            "        with open(path, 'a+') as handle:\n"
            "            fcntl.flock(handle, fcntl.LOCK_EX)\n"
            "            handle.seek(0)\n"
            "            current = int(handle.read().strip() or '0') + delta\n"
            "            peak_path = os.environ['TEST_PEAK']\n"
            "            peak = 0\n"
            "            if os.path.exists(peak_path):\n"
            "                peak = int(open(peak_path).read().strip() or '0')\n"
            "            if current > peak:\n"
            "                open(peak_path, 'w').write(str(current))\n"
            "            handle.seek(0)\n"
            "            handle.truncate()\n"
            "            handle.write(str(current))\n"
            "            fcntl.flock(handle, fcntl.LOCK_UN)\n"
            "    adjust(1)\n"
            "    time.sleep(float(hold))\n"
            "    adjust(-1)\n"
            "hold_up = os.environ.get('TEST_HOLD_UP', '')\n"
            "if hold_up and args[:2] == ['compose', 'up'] and args[-1:] == ['artex']:\n"
            "    time.sleep(float(hold_up))\n"
            "if args[:1] == ['build'] and '-t' in args:\n"
            "    remember_image(args[args.index('-t') + 1])\n"
            "if args[:2] == ['compose', 'build'] and os.environ.get('TEST_POSTGRES_LOCAL_BUILD') == '1':\n"
            "    remember_image('postgres:local-only')\n"
        )
        docker.chmod(0o755)
        (self.root / "scripts" / "check_postgres_version.sh").write_text(
            '#!/usr/bin/env bash\n'
            'printf \'["preflight"]\\n\' >> "$TEST_CALLS"\n'
            'exit "${TEST_PREFLIGHT_EXIT:-0}"\n'
        )
        shutil.copyfile(
            ROOT / "scripts" / "docker_update_lock.sh",
            self.root / "scripts" / "docker_update_lock.sh",
        )
        self.env = os.environ.copy()
        self.env.update(
            PATH=f"{self.root / 'bin'}:{self.env['PATH']}",
            TEST_CALLS=str(self.log),
            TEST_PREFLIGHT_EXIT="0",
            TEST_DOCKER_FAIL="",
            TMPDIR=str(self.root / "tmp"),
            HOME=str(self.root / "home"),
            # Present, and different from HOME, so a lock that still follows
            # XDG_STATE_HOME fails the shared-lock tests below.
            XDG_STATE_HOME=str(self.root / "ignored-xdg"),
            TEST_DOCKER_ID=self.root.name,
            TEST_NET_LOCKS=str(self.net_locks),
            TEST_IMAGE_LOG=str(self.root / "images.log"),
            TEST_TAG_LOG=str(self.root / "tags-published.log"),
        )
        (self.root / "tmp").mkdir()

    def run_script(self, name="update.sh", root=None, env=None, timeout=10):
        root = root or self.root
        env = env or self.env
        result = subprocess.run(
            ["bash", str(root / name)],
            input="1\n",
            text=True,
            capture_output=True,
            env=env,
            cwd=root,
            timeout=timeout,
        )
        text = self.log.read_text() if self.log.exists() else ""
        calls = [json.loads(line) for line in text.splitlines()]
        return result, calls

    def assert_configuration_unchanged(self):
        self.assertEqual((self.root / ".env").read_text(), self.original_env)
        self.assertEqual(
            (self.root / "docker-compose.yml").read_text(), self.original_compose
        )

    def test_update_builds_before_touching_services_and_limits_dependencies(self):
        result, calls = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(
            calls,
            [
                ["info", "--format", "{{.ID}}"],
                ["compose", "version"],
                ["preflight"],
                ["compose", "build", "artex"],
                ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120", "postgres"],
                ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "artex"],
            ],
        )
        self.assert_configuration_unchanged()

    def test_update_mismatch_aborts_before_build_or_service_recreation(self):
        self.env["TEST_PREFLIGHT_EXIT"] = "1"
        result, calls = self.run_script()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(
            calls,
            [["info", "--format", "{{.ID}}"], ["compose", "version"], ["preflight"]],
        )
        self.assertNotIn("更新完成", result.stdout)
        self.assert_configuration_unchanged()

    def test_failed_build_leaves_running_services_alone(self):
        self.env["TEST_DOCKER_FAIL"] = json.dumps(["compose", "build", "artex"])
        result, calls = self.run_script()
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(any("up" in call for call in calls))
        self.assertNotIn("更新完成", result.stdout)
        self.assert_configuration_unchanged()

    def test_unhealthy_postgres_does_not_start_artex(self):
        self.env["TEST_DOCKER_FAIL"] = json.dumps(
            ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120", "postgres"]
        )
        result, calls = self.run_script()
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(any("up" in call and call[-1] == "artex" for call in calls))
        self.assertNotIn("更新完成", result.stdout)

    def test_failed_artex_start_does_not_report_success(self):
        self.env["TEST_DOCKER_FAIL"] = json.dumps(
            ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "artex"]
        )
        result, _ = self.run_script()
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn("更新完成", result.stdout)

    def test_reinstall_mismatch_aborts_before_build_or_service_recreation(self):
        self.env["TEST_PREFLIGHT_EXIT"] = "1"
        result, calls = self.run_script("install.sh")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(
            calls,
            [["compose", "version"], ["info", "--format", "{{.ID}}"], ["compose", "build"], ["preflight"]],
        )
        self.assertFalse(any(call[:2] == ["compose", "up"] for call in calls))
        self.assertNotIn("启动完成", result.stdout)
        self.assert_configuration_unchanged()

    def test_install_checks_database_and_builds_before_startup(self):
        result, calls = self.run_script("install.sh")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(
            calls,
            [
                ["compose", "version"],
                ["info", "--format", "{{.ID}}"],
                ["compose", "build"],
                ["preflight"],
                ["compose", "pull", "traefik"],
                ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120", "postgres"],
                ["compose", "up", "-d", "--no-build", "--pull", "never"],
            ],
        )
        self.assert_configuration_unchanged()

    def test_concurrent_updates_do_not_overlap_image_build(self):
        self.env["TEST_HOLD_BUILD"] = "0.6"
        self.env["TEST_CRITICAL"] = str(self.root / "critical")
        self.env["TEST_PEAK"] = str(self.root / "peak")
        procs = [
            subprocess.Popen(
                ["bash", str(self.root / "update.sh")],
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                env=self.env,
                cwd=self.root,
            )
            for _ in range(2)
        ]
        for proc in procs:
            proc.stdin.write("1\n")
            proc.stdin.flush()
        outputs = [proc.communicate(timeout=15) for proc in procs]
        for proc, (stdout, stderr) in zip(procs, outputs):
            self.assertEqual(proc.returncode, 0, stderr)
            self.assertIn("更新完成", stdout)
        peak = int((self.root / "peak").read_text().strip())
        self.assertEqual(peak, 1)
        calls = [json.loads(line) for line in self.log.read_text().splitlines()]
        # docker info runs before the lock, so the two identity reads can
        # precede either build. The build-and-deploy calls stay serialized.
        info = ["info", "--format", "{{.ID}}"]
        body = [
            ["compose", "version"],
            ["preflight"],
            ["compose", "build", "artex"],
            ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120", "postgres"],
            ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "artex"],
        ]
        self.assertEqual([call for call in calls if call == info], [info, info])
        self.assertEqual([call for call in calls if call != info], body + body)
        self.assert_configuration_unchanged()

    def shell_out(self, script, arg):
        return subprocess.check_output(
            ["bash", "-c", script, "bash", arg], text=True
        ).strip()

    def network_name(self, env):
        return "artex-ymh-update-lock"

    def lock_store(self, env=None):
        env = env or self.env
        return self.net_locks / env.get("TEST_DOCKER_ID", "testdaemon")

    def plant_network(self, name, labels, env=None):
        labels = dict(labels)
        labels.setdefault("artex.lock/host", Path("/etc/machine-id").read_text().strip())
        labels.setdefault("artex.lock/pidns", os.readlink("/proc/self/ns/pid"))
        labels.setdefault("artex.lock/uid", str(os.getuid()))
        labels.setdefault("kind", "container")
        labels.setdefault("running", True)
        labels.setdefault("id", "id-" + name)
        path = self.lock_store(env) / name
        path.mkdir(parents=True, exist_ok=True)
        (path / "labels").write_text(json.dumps(labels))
        return path

    def legacy_lock_path(self, env, checkout):
        key = self.shell_out(
            "cd \"$1\" && pwd -P | cksum | awk '{print $1}'", str(checkout)
        )
        return Path(env["TMPDIR"]) / f"artex-docker-update.{key}.lock"

    def write_checkout(self, root):
        root.mkdir(parents=True, exist_ok=True)
        (root / "scripts").mkdir(exist_ok=True)
        shutil.copyfile(ROOT / "update.sh", root / "update.sh")
        (root / ".env").write_text(self.original_env)
        (root / "docker-compose.yml").write_text(self.original_compose)
        (root / "scripts" / "check_postgres_version.sh").write_text(
            "#!/usr/bin/env bash\n"
            "printf '[\"preflight\"]\\n' >> \"$TEST_CALLS\"\n"
            "exit \"${TEST_PREFLIGHT_EXIT:-0}\"\n"
        )
        shutil.copyfile(
            ROOT / "scripts" / "docker_update_lock.sh",
            root / "scripts" / "docker_update_lock.sh",
        )

    def test_different_checkouts_share_one_daemon_image_lock(self):
        other = self.root / "other-checkout"
        self.write_checkout(other)
        self.env["TEST_HOLD_BUILD"] = "0.6"
        self.env["TEST_CRITICAL"] = str(self.root / "critical")
        self.env["TEST_PEAK"] = str(self.root / "peak")
        procs = [
            subprocess.Popen(
                ["bash", str(checkout / "update.sh")],
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                env=self.env,
                cwd=checkout,
            )
            for checkout in (self.root, other)
        ]
        for proc in procs:
            proc.stdin.write("1\n")
            proc.stdin.flush()
        outputs = [proc.communicate(timeout=15) for proc in procs]
        for proc, (stdout, stderr) in zip(procs, outputs):
            self.assertEqual(proc.returncode, 0, stderr)
            self.assertIn("更新完成", stdout)
        peak = int((self.root / "peak").read_text().strip())
        self.assertEqual(peak, 1)
        calls = [json.loads(line) for line in self.log.read_text().splitlines()]
        info = ["info", "--format", "{{.ID}}"]
        body = [
            ["compose", "version"],
            ["preflight"],
            ["compose", "build", "artex"],
            ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120", "postgres"],
            ["compose", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "artex"],
        ]
        self.assertEqual([call for call in calls if call == info], [info, info])
        self.assertEqual([call for call in calls if call != info], body + body)

    def test_lock_file_is_private_and_existing_contents_survive(self):
        planted = self.root / "home" / "old-lock"
        planted.parent.mkdir(parents=True)
        planted.write_text("keep-new\n")
        legacy = self.legacy_lock_path(self.env, self.root)
        legacy.write_text("keep-old\n")
        result, _ = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(planted.read_text(), "keep-new\n")
        self.assertEqual(legacy.read_text(), "keep-old\n")
        self.assertEqual(list(Path(self.env["TMPDIR"]).glob("artex-docker-update*")), [legacy])

    def test_upgrade_backups_are_excluded_from_the_build_context(self):
        import re
        guide = (ROOT / "docs" / "POSTGRES-UPGRADE.md").read_text()
        dirs = set(re.findall(r'backup_dir="\$PWD/([^/"]+)/', guide))
        self.assertEqual(dirs, {"backups"})
        patterns = [
            line.strip().strip("/")
            for line in (ROOT / ".dockerignore").read_text().splitlines()
            if line.strip() and not line.lstrip().startswith("#")
        ]
        self.assertIn("backups", patterns)
        self.assertIn(".env", patterns)
        self.assertIn(".env.*", patterns)
        self.assertIn("!.env.example", patterns)
        self.assertIn("config.json", patterns)

        from fnmatch import fnmatch

        def excluded(name):
            ignored = False
            for pattern in patterns:
                negate = pattern.startswith("!")
                token = pattern[1:] if negate else pattern
                if fnmatch(name, token):
                    ignored = not negate
            return ignored

        self.assertTrue(excluded("backups"))
        self.assertTrue(excluded(".env"))
        self.assertTrue(excluded(".env.local"))
        self.assertTrue(excluded("config.json"))
        self.assertFalse(excluded(".env.example"))

    def test_lock_directory_checks_do_not_need_gnu_stat(self):
        # macOS stat is BSD stat, which has no -c option.
        bsd_stat = self.root / "bin" / "stat"
        bsd_stat.write_text(
            "#!/bin/sh\n"
            "if [ \"$1\" = -c ]; then\n"
            "  echo 'stat: illegal option -- c' >&2\n"
            "  exit 1\n"
            "fi\n"
            "exec /usr/bin/stat \"$@\"\n"
        )
        bsd_stat.chmod(0o755)
        result, calls = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(["preflight"], calls)

    def test_lock_refuses_symlink_without_truncating_the_target(self):
        victim = self.root / "victim"
        victim.write_text("precious")
        legacy = self.legacy_lock_path(self.env, self.root)
        legacy_victim = self.root / "legacy-victim"
        legacy_victim.write_text("legacy-precious")
        legacy.symlink_to(legacy_victim)
        shared = Path("/tmp/artex-ymh-update-locks")
        shared.mkdir(exist_ok=True)
        link = shared / "docker-update.lock"
        if link.exists() or link.is_symlink():
            link.unlink()
        link.symlink_to(victim)
        self.addCleanup(shutil.rmtree, shared, True)
        result, calls = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(victim.read_text(), "precious")
        self.assertEqual(legacy_victim.read_text(), "legacy-precious")
        self.assertTrue(any(call[:2] == ["compose", "build"] for call in calls))

    def path_without_flock(self):
        bindir = self.root / "path-no-flock"
        bindir.mkdir(exist_ok=True)
        for name in (
            "bash",
            "awk",
            "cksum",
            "stat",
            "find",
            "id",
            "chmod",
            "date",
            "tr",
            "sed",
            "ps",
            "readlink",
            "hostname",
            "python3",
            "mktemp",
            "mkdir",
            "cat",
            "rm",
            "sleep",
            "readlink",
            "dirname",
            "basename",
        ):
            source = shutil.which(name)
            dest = bindir / name
            if source and not dest.exists():
                dest.symlink_to(source)
        return f"{self.root / 'bin'}:{bindir}"

    def dead_pid(self):
        proc = subprocess.Popen(["true"])
        proc.wait()
        return proc.pid

    def proc_start(self, pid):
        rest = Path(f"/proc/{pid}/stat").read_text().split(") ", 1)[1]
        return rest.split()[19]

    def test_directory_lock_stale_takeover_rechecks_before_removing(self):
        env = self.env.copy()
        winner = subprocess.Popen(["sleep", "30"])
        self.addCleanup(winner.kill)
        net = self.network_name(env)
        self.plant_network(net, {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "dead",
            "artex.lock/wall": "1",
        })
        env["TEST_SWAP_LOCK"] = "1"
        env["TEST_LIVE_PID"] = str(winner.pid)
        env["TEST_LIVE_START"] = self.proc_start(winner.pid)
        proc = subprocess.Popen(
            ["bash", str(self.root / "update.sh")],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            text=True, env=env, cwd=self.root,
        )
        self.addCleanup(lambda: proc.poll() is None and proc.kill())
        proc.stdin.write("1\n")
        proc.stdin.flush()
        mark = self.lock_store(env) / ".swapped-lock"
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline and not mark.exists():
            time.sleep(0.05)
        calls = self.log.read_text() if self.log.exists() else ""
        self.assertTrue(mark.exists(), "stale owner was never read")
        self.assertNotIn('"build"', calls, "took a live lock away from its owner")
        labels = json.loads((self.lock_store(env) / net / "labels").read_text())
        self.assertEqual(labels["artex.lock/pid"], str(winner.pid))
        shutil.rmtree(self.lock_store(env) / net)
        stdout, stderr = proc.communicate(timeout=10)
        self.assertEqual(proc.returncode, 0, stderr)
        self.assertIn("更新完成", stdout)

    def test_directory_lock_left_by_dead_owner_is_reaped(self):
        env = self.env.copy()
        net = self.network_name(env)
        self.plant_network(net, {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "dead",
            "artex.lock/wall": "1",
        })
        self.plant_network(net + "reap", {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "dead",
            "artex.lock/wall": "1",
        })
        result, calls = self.run_script(env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(any(call[:3] == ["compose", "build", "artex"] for call in calls))
        self.assertFalse((self.lock_store(env) / net).exists())
        self.assertFalse((self.lock_store(env) / (net + "reap")).exists())

    def test_directory_lock_signals_exit_before_compose_up(self):
        env = self.env.copy()
        env["PATH"] = self.path_without_flock()
        env["TEST_HOLD_BUILD"] = "1.5"
        env["TEST_CRITICAL"] = str(self.root / "critical")
        env["TEST_PEAK"] = str(self.root / "peak")
        for sig, status in ((signal.SIGTERM, 143), (signal.SIGINT, 130)):
            with self.subTest(signal=sig):
                self.log.write_text("")
                proc = subprocess.Popen(
                    ["bash", str(self.root / "update.sh")],
                    stdin=subprocess.PIPE,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.PIPE,
                    text=True,
                    env=env,
                    cwd=self.root,
                )
                proc.stdin.write("1\n")
                proc.stdin.flush()
                deadline = time.monotonic() + 15
                while time.monotonic() < deadline:
                    if self.log.exists() and '"build"' in self.log.read_text():
                        break
                    if proc.poll() is not None:
                        break
                    time.sleep(0.05)
                proc.send_signal(sig)
                stdout, stderr = proc.communicate(timeout=10)
                self.assertEqual(proc.returncode, status, stderr)
                self.assertNotIn("更新完成", stdout)
                calls = [json.loads(line) for line in self.log.read_text().splitlines()]
                self.assertTrue(any(call[:3] == ["compose", "build", "artex"] for call in calls))
                self.assertFalse(any("up" in call for call in calls), calls)
                self.assertFalse((self.lock_store(env) / self.network_name(env)).exists())

    def hold_build(self, env):
        env = env.copy()
        env["TEST_HOLD_BUILD"] = "0.6"
        env["TEST_CRITICAL"] = str(self.root / "critical")
        env["TEST_PEAK"] = str(self.root / "peak")
        return env

    def assert_serialized(self, envs, scripts):
        procs = [
            subprocess.Popen(
                ["bash", str(self.root / script)],
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                env=env,
                cwd=self.root,
            )
            for env, script in zip(envs, scripts)
        ]
        for proc in procs:
            proc.stdin.write("1\n")
            proc.stdin.flush()
        outputs = [proc.communicate(timeout=20) for proc in procs]
        for proc, (stdout, stderr) in zip(procs, outputs):
            self.assertEqual(proc.returncode, 0, stderr)
            self.assertTrue("更新完成" in stdout or "启动完成" in stdout, stdout)
        peak = int((self.root / "peak").read_text().strip())
        self.assertEqual(peak, 1)

    def test_update_script_stays_executable(self):
        recorded = subprocess.check_output(
            ["git", "ls-files", "-s", "--", "update.sh"],
            cwd=ROOT,
            text=True,
        )
        self.assertTrue(recorded.startswith("100755 "), recorded)

    def test_flock_and_directory_callers_share_one_lock(self):
        with_flock = self.hold_build(self.env)
        without = self.hold_build(self.env)
        without["PATH"] = self.path_without_flock()
        self.env = with_flock
        self.assert_serialized((with_flock, without), ("update.sh", "update.sh"))

    def test_default_socket_spelling_shares_the_lock(self):
        plain = self.hold_build(self.env)
        explicit = self.hold_build(self.env)
        explicit["DOCKER_HOST"] = "unix:///var/run/docker.sock/"
        self.env = plain
        self.assert_serialized((plain, explicit), ("update.sh", "update.sh"))

    def test_xdg_state_home_does_not_split_the_lock(self):
        first = self.hold_build(self.env)
        second = self.hold_build(self.env)
        second["XDG_STATE_HOME"] = str(self.root / "other-xdg")
        self.env = first
        self.assert_serialized((first, second), ("update.sh", "update.sh"))

    def test_install_and_update_share_the_image_lock(self):
        env = self.hold_build(self.env)
        self.env = env
        self.assert_serialized((env, env), ("update.sh", "install.sh"))

    def test_reaper_without_pid_stops_instead_of_spinning(self):
        net = self.network_name(self.env)
        self.plant_network(net, {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "dead",
            "artex.lock/wall": "1",
        })
        reaper = self.plant_network(net + "reap", {})
        started = time.monotonic()
        result, calls = self.run_script(timeout=20)
        elapsed = time.monotonic() - started
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("没有进程号", result.stderr)
        self.assertGreaterEqual(elapsed, 3)
        self.assertLess(elapsed, 15)
        self.assertTrue(reaper.is_dir())
        self.assertFalse(any(call[:2] == ["compose", "build"] for call in calls))

    def test_different_homes_and_host_spellings_share_one_daemon_lock(self):
        first = self.hold_build(self.env)
        second = self.hold_build(self.env)
        second["HOME"] = str(self.root / "other-home")
        first["DOCKER_HOST"] = "unix://localhost/var/run/docker.sock"
        second["DOCKER_HOST"] = "tcp://127.0.0.1:2375"
        second["DOCKER_CONTEXT"] = "remote"
        self.env = first
        self.assert_serialized((first, second), ("update.sh", "update.sh"))
        self.assertEqual(self.network_name(first), self.network_name(second))
        self.assertFalse(str(self.network_name(first)).startswith(str(first["HOME"])))

    def test_different_daemon_ids_do_not_share_the_lock(self):
        first = self.hold_build(self.env)
        second = self.hold_build(self.env)
        second["TEST_DOCKER_ID"] = self.root.name + "other"
        self.env = first
        procs = [
            subprocess.Popen(
                ["bash", str(self.root / "update.sh")],
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                env=env,
                cwd=self.root,
            )
            for env in (first, second)
        ]
        for proc in procs:
            proc.stdin.write("1\n")
            proc.stdin.flush()
        outputs = [proc.communicate(timeout=15) for proc in procs]
        for proc, (stdout, stderr) in zip(procs, outputs):
            self.assertEqual(proc.returncode, 0, stderr)
            self.assertIn("更新完成", stdout)
        self.assertEqual(int((self.root / "peak").read_text().strip()), 2)
        self.assertEqual(self.network_name(first), self.network_name(second))

    def test_reused_pid_does_not_block_the_directory_lock(self):
        env = self.env.copy()
        holder = subprocess.Popen(["sleep", "60"])
        self.addCleanup(lambda: holder.poll() is None and holder.kill())
        net = self.network_name(env)
        self.plant_network(net, {
            "artex.lock/pid": str(holder.pid),
            "artex.lock/start": "1",
            "artex.lock/wall": str(int(time.time())),
        })
        result, calls = self.run_script(env=env, timeout=8)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(any(call[:3] == ["compose", "build", "artex"] for call in calls))

    def test_dead_pid_is_reaped_without_the_two_hour_bound(self):
        env = self.env.copy()
        net = self.network_name(env)
        self.plant_network(net, {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "",
            "artex.lock/wall": str(int(time.time())),
        })
        started = time.monotonic()
        result, calls = self.run_script(env=env, timeout=8)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertLess(time.monotonic() - started, 5)
        self.assertTrue(any(call[:3] == ["compose", "build", "artex"] for call in calls))

    def test_replaced_reaper_is_not_removed(self):
        holder = subprocess.Popen(["sleep", "30"])
        self.addCleanup(holder.kill)
        net = self.network_name(self.env)
        self.plant_network(net, {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "dead",
            "artex.lock/wall": "1",
        })
        reaper = self.plant_network(net + "reap", {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "dead",
            "artex.lock/wall": "1",
        })
        env = self.env.copy()
        env["TEST_SWAP_REAPER"] = "1"
        env["TEST_LIVE_PID"] = str(holder.pid)
        env["TEST_LIVE_START"] = self.proc_start(holder.pid)
        proc = subprocess.Popen(
            ["bash", str(self.root / "update.sh")],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            text=True, env=env, cwd=self.root,
        )
        self.addCleanup(lambda: proc.poll() is None and proc.kill())
        proc.stdin.write("1\n")
        proc.stdin.flush()
        mark = self.lock_store() / ".swapped"
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline and not mark.exists():
            time.sleep(0.05)
        self.assertTrue(mark.exists(), "reaper owner was never read")
        self.assertTrue(reaper.is_dir())
        labels = json.loads((reaper / "labels").read_text())
        self.assertEqual(labels["artex.lock/pid"], str(holder.pid))
        proc.kill()

    def test_unreadable_start_time_stops_at_the_bound(self):
        holder = subprocess.Popen(["sleep", "30"])
        self.addCleanup(lambda: holder.poll() is None and holder.kill())
        net = self.network_name(self.env)
        planted = self.plant_network(net, {
            "artex.lock/pid": str(holder.pid),
            "artex.lock/start": "",
            "artex.lock/wall": "1",
        })
        started = time.monotonic()
        result, calls = self.run_script(timeout=8)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("两小时上限已到", result.stderr)
        self.assertLess(time.monotonic() - started, 5)
        self.assertTrue(planted.is_dir())
        labels = json.loads((planted / "labels").read_text())
        self.assertEqual(labels["artex.lock/pid"], str(holder.pid))
        self.assertFalse(any(call[:2] == ["compose", "build"] for call in calls))

    def test_unreadable_start_time_waits_inside_the_bound(self):
        holder = subprocess.Popen(["sleep", "30"])
        self.addCleanup(lambda: holder.poll() is None and holder.kill())
        net = self.network_name(self.env)
        planted = self.plant_network(net, {
            "artex.lock/pid": str(holder.pid),
            "artex.lock/start": "",
            "artex.lock/wall": str(int(time.time())),
        })
        proc = subprocess.Popen(
            ["bash", str(self.root / "update.sh")],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            text=True, env=self.env, cwd=self.root,
        )
        self.addCleanup(lambda: proc.poll() is None and proc.kill())
        proc.stdin.write("1\n")
        proc.stdin.flush()
        time.sleep(1.2)
        self.assertIsNone(proc.poll(), "stopped before the two-hour bound")
        labels = json.loads((planted / "labels").read_text())
        self.assertEqual(labels["artex.lock/pid"], str(holder.pid))
        calls = self.log.read_text() if self.log.exists() else ""
        self.assertNotIn('"build"', calls)
        proc.kill()

    def test_other_host_does_not_reap_a_live_lock(self):
        holder = subprocess.Popen(["sleep", "30"])
        self.addCleanup(lambda: holder.poll() is None and holder.kill())
        net = self.network_name(self.env)
        planted = self.plant_network(net, {
            "artex.lock/pid": str(holder.pid),
            "artex.lock/start": self.proc_start(holder.pid),
            "artex.lock/wall": str(int(time.time())),
            "artex.lock/host": "not-this-machine",
        })
        result, calls = self.run_script(timeout=8)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("另一台主机或另一个 PID namespace", result.stderr)
        self.assertTrue(planted.is_dir())
        labels = json.loads((planted / "labels").read_text())
        self.assertEqual(labels["artex.lock/pid"], str(holder.pid))
        self.assertFalse(any(call[:2] == ["compose", "build"] for call in calls))

    def test_other_pid_namespace_does_not_reap_a_live_lock(self):
        holder = subprocess.Popen(["sleep", "30"])
        self.addCleanup(lambda: holder.poll() is None and holder.kill())
        net = self.network_name(self.env)
        planted = self.plant_network(net, {
            "artex.lock/pid": str(holder.pid),
            "artex.lock/start": self.proc_start(holder.pid),
            "artex.lock/wall": str(int(time.time())),
        })
        result = subprocess.run(
            [
                "unshare", "--user", "--map-root-user", "--pid", "--fork", "--mount-proc",
                "bash", str(self.root / "update.sh"),
            ],
            input="1\n",
            text=True,
            capture_output=True,
            env=self.env,
            cwd=self.root,
            timeout=15,
        )
        self.assertNotEqual(result.returncode, 0, result.stderr)
        self.assertIn("另一个 PID namespace", result.stderr)
        self.assertTrue(planted.is_dir())
        labels = json.loads((planted / "labels").read_text())
        self.assertEqual(labels["artex.lock/pid"], str(holder.pid))
        calls = self.log.read_text() if self.log.exists() else ""
        self.assertNotIn('"build"', calls)

    def test_reaper_removes_network_by_id_not_name(self):
        holder = subprocess.Popen(["sleep", "30"])
        self.addCleanup(lambda: holder.poll() is None and holder.kill())
        net = self.network_name(self.env)
        planted = self.plant_network(net, {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "dead",
            "artex.lock/wall": "1",
            "id": "old-lock-id",
        })
        env = self.env.copy()
        env["TEST_REPLACE_LOCK"] = "1"
        env["TEST_LIVE_PID"] = str(holder.pid)
        env["TEST_LIVE_START"] = self.proc_start(holder.pid)
        proc = subprocess.Popen(
            ["bash", str(self.root / "update.sh")],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            text=True, env=env, cwd=self.root,
        )
        self.addCleanup(lambda: proc.poll() is None and proc.kill())
        proc.stdin.write("1\n")
        proc.stdin.flush()
        mark = self.lock_store() / ".replaced"
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline and not mark.exists():
            time.sleep(0.05)
        self.assertTrue(mark.exists(), "lock identity was never read")
        self.assertTrue(planted.is_dir(), "replacement network was removed by name")
        labels = json.loads((planted / "labels").read_text())
        self.assertEqual(labels["id"], "replacement-id")
        self.assertEqual(labels["artex.lock/pid"], str(holder.pid))
        removed = (self.lock_store() / "rm.log").read_text() if (self.lock_store() / "rm.log").exists() else ""
        self.assertNotIn(net, removed.splitlines())
        self.assertNotIn("replacement-id", removed.splitlines())
        calls = self.log.read_text() if self.log.exists() else ""
        self.assertNotIn('"build"', calls)
        proc.kill()

    def test_hidden_other_uid_is_not_reaped(self):
        net = self.network_name(self.env)
        planted = self.plant_network(net, {
            "artex.lock/pid": str(self.dead_pid()),
            "artex.lock/start": "hidden",
            "artex.lock/wall": str(int(time.time())),
            "artex.lock/uid": "65534",
        })
        result, calls = self.run_script(timeout=8)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("其他用户", result.stderr)
        self.assertTrue(planted.is_dir())
        labels = json.loads((planted / "labels").read_text())
        self.assertEqual(labels["artex.lock/uid"], "65534")
        self.assertFalse(any(call[:2] == ["compose", "build"] for call in calls))

    def test_network_and_container_prune_keep_the_running_lock(self):
        env = self.hold_build(self.env)
        env["TEST_HOLD_BUILD"] = "1.2"
        procs = [
            subprocess.Popen(
                ["bash", str(self.root / "update.sh")],
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                env=env,
                cwd=self.root,
            )
            for _ in range(2)
        ]
        for proc in procs:
            proc.stdin.write("1\n")
            proc.stdin.flush()
        deadline = time.monotonic() + 15
        held = None
        while time.monotonic() < deadline and held is None:
            store = self.lock_store(env)
            if store.is_dir():
                candidates = store.iterdir()
            else:
                candidates = []
            for path in candidates:
                if path.is_dir() and (path / "labels").is_file():
                    held = path
                    break
            time.sleep(0.05)
        self.assertIsNotNone(held, "lock container was not created")
        for command in (["network", "prune", "-f"], ["container", "prune", "-f"]):
            pruned = subprocess.run(
                [str(self.root / "bin" / "docker"), *command],
                env=env,
                text=True,
                capture_output=True,
                timeout=10,
            )
            self.assertEqual(pruned.returncode, 0, pruned.stderr)
        self.assertTrue(held.is_dir(), "prune removed the running lock")
        outputs = [proc.communicate(timeout=20) for proc in procs]
        for proc, (stdout, stderr) in zip(procs, outputs):
            self.assertEqual(proc.returncode, 0, stderr)
            self.assertIn("更新完成", stdout)
        self.assertEqual(int((self.root / "peak").read_text().strip()), 1)

    def test_lock_directory_without_pid_stops(self):
        net = self.plant_network(self.network_name(self.env), {})
        result, calls = self.run_script(timeout=20)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("更新锁没有进程号", result.stderr)
        self.assertTrue(net.is_dir())
        self.assertFalse(any(call[:2] == ["compose", "build"] for call in calls))

    def test_update_keeps_the_documented_pg17_override(self):
        env = self.env.copy()
        env.pop("COMPOSE_FILE", None)
        env["TEST_COMPOSE_LOG"] = str(self.root / "compose.log")
        (self.root / "docker-compose.override.yml").write_text(
            "volumes:\n  pgdata:\n    name: artex-ymh_pgdata17\n"
        )
        result, calls = self.run_script(env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(["preflight"], calls)
        self.assertIn("artex-ymh_pgdata17", (self.root / "compose.log").read_text())

    def test_update_keeps_compose_file_set_only_in_dotenv(self):
        env = self.env.copy()
        env.pop("COMPOSE_FILE", None)
        env["TEST_COMPOSE_LOG"] = str(self.root / "compose.log")
        (self.root / "pg17.yml").write_text(
            "volumes:\n  pgdata:\n    name: artex-ymh_pgdata17\n"
        )
        (self.root / ".env").write_text(
            self.original_env + "COMPOSE_FILE=docker-compose.yml:pg17.yml\n"
        )
        result, calls = self.run_script(env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(["preflight"], calls)
        self.assertIn("artex-ymh_pgdata17", (self.root / "compose.log").read_text())
        self.assertIn("COMPOSE_FILE=docker-compose.yml:pg17.yml\n", (self.root / ".env").read_text())

    def test_successful_update_publishes_artex_local(self):
        result, _ = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        published = (self.root / "tags-published.log").read_text().splitlines()
        self.assertEqual(len(published), 1)
        _tag, source, dest = published[0].split(" ", 2)
        self.assertTrue(source.startswith("artex-ymh:build-"))
        self.assertEqual(dest, "artex-ymh:local")

    def test_apple_mktemp_can_run_twice(self):
        (self.root / "bin" / "mktemp").write_text(
            "#!/usr/bin/env python3\n"
            "import os, sys, tempfile\n"
            "args = sys.argv[1:]\n"
            "make_dir = False\n"
            "if args and args[0] == '-d':\n"
            "    make_dir = True\n"
            "    args = args[1:]\n"
            "if len(args) != 1:\n"
            "    sys.stderr.write('mktemp: bad args\\n')\n"
            "    sys.exit(1)\n"
            "template = args[0]\n"
            "if not template.endswith('XXXXXX'):\n"
            "    if os.path.exists(template):\n"
            "        sys.stderr.write('mktemp: mkstemp failed: File exists\\n')\n"
            "        sys.exit(1)\n"
            "    if make_dir:\n"
            "        os.mkdir(template, 0o700)\n"
            "    else:\n"
            "        open(template, 'x').close()\n"
            "    print(template)\n"
            "    sys.exit(0)\n"
            "prefix = template[:-6]\n"
            "parent = os.path.dirname(prefix) or '.'\n"
            "base = os.path.basename(prefix)\n"
            "os.makedirs(parent, exist_ok=True)\n"
            "if make_dir:\n"
            "    print(tempfile.mkdtemp(prefix=base, dir=parent))\n"
            "else:\n"
            "    fd, path = tempfile.mkstemp(prefix=base, dir=parent)\n"
            "    os.close(fd)\n"
            "    print(path)\n"
        )
        (self.root / "bin" / "mktemp").chmod(0o755)
        first, _ = self.run_script()
        self.assertEqual(first.returncode, 0, first.stderr)
        second, _ = self.run_script()
        self.assertEqual(second.returncode, 0, second.stderr)

    def test_lock_diagnostics_stay_inside_a_private_directory(self):
        env = self.env.copy()
        env["TEST_ERR_LOG"] = str(self.root / "err-paths.txt")
        result, _ = self.run_script(env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        text = (self.root / "err-paths.txt").read_text()
        rows = [line.split("\t") for line in text.splitlines()]
        self.assertGreaterEqual(len(rows), 2)
        parents = set()
        for kind, path, mode in rows:
            self.assertIn(kind, ("create", "start"))
            self.assertNotIn("/artex-lock-create-", path)
            self.assertNotIn("/artex-lock-start-", path)
            self.assertIn("/artex-lock.", path)
            self.assertEqual(mode, "0o700")
            parents.add(str(Path(path).parent))
        self.assertEqual(len(parents), 1)

    def test_colon_daemon_id_reaches_preflight(self):
        env = self.env.copy()
        env["TEST_DOCKER_ID"] = "7TRN:RDBF:BCKI:6M5W:ZJ5Q:ABCD:EFGH:IJKL:MNOP:QRST:UVWX:YZ12"
        result, calls = self.run_script(env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(["preflight"], calls)
        result, calls = self.run_script("install.sh", env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(["preflight"], calls)

    def test_killed_shell_build_cannot_replace_the_next_image(self):
        env = self.hold_build(self.env)
        env["TEST_HOLD_BUILD"] = "1.2"
        env["TEST_BUILD_TAG_LOG"] = str(self.root / "tags.log")
        proc = subprocess.Popen(
            ["bash", str(self.root / "update.sh")],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            env=env,
            cwd=self.root,
        )
        proc.stdin.write("1\n")
        proc.stdin.flush()
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline and not (self.root / "tags.log").exists():
            time.sleep(0.05)
        self.assertTrue((self.root / "tags.log").exists(), "first build did not record an image")
        proc.kill()
        proc.wait(timeout=5)
        result, calls = self.run_script(env=env, timeout=15)
        self.assertEqual(result.returncode, 0, result.stderr)
        lines = (self.root / "tags.log").read_text().splitlines()
        builds = [line.split(" ", 1)[1] for line in lines if line.startswith("build ")]
        ups = [line.split(" ", 1)[1] for line in lines if line.startswith("up ")]
        self.assertGreaterEqual(len(builds), 2)
        self.assertEqual(ups, [builds[-1]])
        self.assertNotEqual(builds[0], builds[-1])
        self.assertTrue(builds[-1].startswith("artex-ymh:build-"))
        self.assertTrue(any(call[:3] == ["compose", "build", "artex"] for call in calls))

    def test_install_starts_the_image_preflight_checked(self):
        self.env["TEST_COMPOSE_LOG"] = str(self.root / "compose.log")
        result, calls = self.run_script("install.sh")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertLess(calls.index(["compose", "build"]), calls.index(["preflight"]))
        ups = [call for call in calls if call[:2] == ["compose", "up"]]
        self.assertEqual(len(ups), 2)
        for up in ups:
            self.assertIn("--no-build", up)
            pull = up[up.index("--pull") + 1]
            self.assertEqual(pull, "never")
        pinned = (self.root / "compose.log").read_text()
        self.assertIn("sha256:testedpostgres", pinned)
        self.assertIn("pull_policy: never", pinned)

    def test_lock_start_failure_is_not_self_contention(self):
        env = self.env.copy()
        env["TEST_START_FAIL"] = "1"
        started = time.monotonic()
        result, calls = self.run_script(env=env, timeout=8)
        self.assertNotEqual(result.returncode, 0, result.stderr)
        self.assertIn("executable file not found", result.stderr)
        self.assertIn("无法启动", result.stderr)
        self.assertNotIn("另一个更新正在构建", result.stdout + result.stderr)
        self.assertLess(time.monotonic() - started, 3)
        store = self.lock_store(env)
        if store.exists():
            self.assertFalse(any(path.is_dir() for path in store.iterdir()))
        self.assertFalse(any(call[:2] == ["compose", "build"] for call in calls))

    def test_dotenv_postgres_image_is_used_when_the_shell_is_unset(self):
        env = self.env.copy()
        env.pop("POSTGRES_IMAGE", None)
        env["TEST_CACHED_IMAGES"] = "postgres:17-alpine"
        env["TEST_PULL_FAIL"] = "1"
        (self.root / ".env").write_text(
            "POSTGRES_PASSWORD=fixture-only\nPOSTGRES_IMAGE=postgres:17-alpine\n"
        )
        (self.root / "docker-compose.yml").write_text(
            "services:\n"
            "  postgres:\n"
            "    image: ${POSTGRES_IMAGE:-postgres:16-alpine}\n"
            "  artex:\n"
            "    image: artex-ymh:local\n"
        )
        result, calls = self.run_script(env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("更新完成", result.stdout)
        self.assertTrue(any(call[:3] == ["compose", "build", "artex"] for call in calls))
        image_log = (self.root / "images.log").read_text()
        self.assertIn("inspect postgres:17-alpine", image_log)
        self.assertNotIn("postgres:16-alpine", image_log)
        self.assertNotIn("pull ", image_log)
        self.assertEqual(
            (self.root / ".env").read_text(),
            "POSTGRES_PASSWORD=fixture-only\nPOSTGRES_IMAGE=postgres:17-alpine\n",
        )

    def test_image_pin_keeps_volume_selected_by_compose_env_files(self):
        env = self.env.copy()
        env.pop("COMPOSE_FILE", None)
        override = self.root / "volume-override.yml"
        override.write_text("volumes:\n  pgdata:\n    name: existing_database\n")
        envfile = self.root / "cutover.env"
        envfile.write_text(f"COMPOSE_FILE={override}\n")
        env["COMPOSE_ENV_FILES"] = str(envfile)
        env["TEST_VOLUME_LOG"] = str(self.root / "volumes.log")
        env["TEST_COMPOSE_LOG"] = str(self.root / "compose.log")
        result, calls = self.run_script(env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(["preflight"], calls)
        names = [
            line.split(" ", 1)[1]
            for line in (self.root / "volumes.log").read_text().splitlines()
            if line.startswith("config ")
        ]
        self.assertGreaterEqual(len(names), 2)
        self.assertEqual(set(names), {"existing_database"})
        rendered = (self.root / "compose.log").read_text()
        self.assertIn("existing_database", rendered)
        self.assertNotIn("reviewproject_pgdata", rendered)

    def test_local_only_postgres_image_is_not_pulled_before_its_build(self):
        env = self.env.copy()
        env["TEST_POSTGRES_LOCAL_BUILD"] = "1"
        env["TEST_CACHED_IMAGES"] = "unrelated:cached"
        env["TEST_PULL_FAIL"] = "1"
        result, calls = self.run_script("install.sh", env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        image_log = (self.root / "images.log").read_text()
        self.assertIn("inspect postgres:local-only", image_log)
        self.assertIn("inspect artex-ymh-lock:local", image_log)
        self.assertNotIn("pull ", image_log)
        self.assertFalse(any(call[:3] == ["compose", "build", "postgres"] for call in calls))
        lock_build = next(
            i for i, call in enumerate(calls)
            if call[:1] == ["build"] and "artex-ymh-lock:local" in call
        )
        project_build = calls.index(["compose", "build"])
        self.assertLess(lock_build, project_build)
        self.assertIn(["preflight"], calls)

    def test_killed_shell_during_compose_up_keeps_the_lock(self):
        env = self.env.copy()
        env["TEST_HOLD_UP"] = "2"
        env["TEST_BUILD_TAG_LOG"] = str(self.root / "tags.log")
        proc = subprocess.Popen(
            ["bash", str(self.root / "update.sh")],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            env=env,
            cwd=self.root,
        )
        self.addCleanup(lambda: proc.poll() is None and proc.kill())
        proc.stdin.write("1\n")
        proc.stdin.flush()
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            text = (self.root / "tags.log").read_text() if (self.root / "tags.log").exists() else ""
            if any(line.startswith("up ") for line in text.splitlines()):
                break
            time.sleep(0.05)
        else:
            self.fail("compose up did not start")
        proc.kill()
        proc.wait(timeout=5)
        lock = self.lock_store(env) / self.network_name(env)
        labels = json.loads((lock / "labels").read_text())
        children = Path(labels["artex.lock/piddir"], "children").read_text().split()
        self.assertTrue(children)
        self.assertTrue(any(Path("/proc", pid).is_dir() for pid in children))
        second_env = env.copy()
        second_env.pop("TEST_HOLD_UP", None)
        second = subprocess.Popen(
            ["bash", str(self.root / "update.sh")],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            env=second_env,
            cwd=self.root,
        )
        self.addCleanup(lambda: second.poll() is None and second.kill())
        second.stdin.write("1\n")
        second.stdin.flush()
        window = time.monotonic() + 1
        while time.monotonic() < window:
            lines = (self.root / "tags.log").read_text().splitlines()
            builds = [line for line in lines if line.startswith("build ")]
            ups = [line for line in lines if line.startswith("up ")]
            self.assertEqual(len(builds), 1)
            self.assertEqual(len(ups), 1)
            self.assertIsNone(second.poll())
            time.sleep(0.05)
        stdout, stderr = second.communicate(timeout=15)
        self.assertEqual(second.returncode, 0, stderr)
        self.assertIn("更新完成", stdout)
        ups = [line for line in (self.root / "tags.log").read_text().splitlines() if line.startswith("up ")]
        self.assertGreaterEqual(len(ups), 2)


if __name__ == "__main__":
    unittest.main()
