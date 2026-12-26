"""Cross-host typed record, digest and no-follow filesystem acceptance."""

import hashlib
import json
import os
import shutil
from pathlib import Path
import signal
import struct
import subprocess
import sys
import tempfile
import time


def check_watch(command, environment):
	"""Observe a dangling symlink changing between two absent destinations."""
	with tempfile.TemporaryDirectory() as directory:
		project = Path(directory)
		(project / 'anchor').write_text('anchor')
		os.symlink('absent', project / 'dangling')
		(project / 'Makefile.km').write_text('task watch-link : ./anchor\n\tprintf %s (readlink ./dangling) > watched\n')
		with (project / 'watch.log').open('w') as log:
			process = subprocess.Popen(command + ['--watch', 'watch-link'], cwd=project, env=environment, stdout=log, stderr=log, start_new_session=True)
			try:
				for target in ['absent', 'also-absent']:
					if target != 'absent':
						(project / 'dangling').unlink()
						os.symlink(target, project / 'dangling')
					deadline = time.monotonic() + 15
					while not (project / 'watched').exists() or (project / 'watched').read_text() != target:
						assert process.poll() is None, (project / 'watch.log').read_text()
						assert time.monotonic() < deadline, (project / 'watch.log').read_text()
						time.sleep(0.05)
			finally:
				if process.poll() is None: os.killpg(process.pid, signal.SIGTERM)
				try: process.wait(timeout=5)
				except subprocess.TimeoutExpired:
					os.killpg(process.pid, signal.SIGKILL)
					process.wait(timeout=5)


def check_digest_store(binary, command, environment):
	"""Use the same digest record on both hosts, without trusting stale metadata."""
	with tempfile.TemporaryDirectory() as directory:
		project = Path(directory).resolve()
		environment = dict(environment, HOME=str(project), XDG_CACHE_HOME=str(project / 'cache'))
		cache = project / ('Library/Caches' if sys.platform == 'darwin' else 'cache')
		source = project / 'input'
		data = b'x' * (256 << 10)
		source.write_bytes(data)
		# A whole-second mtime can be restored exactly on either platform.
		now = int(time.time())
		os.utime(source, (now, now))
		(project / 'Makefile.km').write_text('rule ./hash : ./input = digest "sha256" (read ./input)\n')
		record = cache / 'kame/digests' / hashlib.sha256(os.fsencode(source)).hexdigest()
		stamp = source.stat()
		expected = struct.pack('<4sQQQqq32s', b'KDM1', stamp.st_dev, stamp.st_ino, stamp.st_size,
		                       stamp.st_mtime_ns, stamp.st_ctime_ns, hashlib.sha256(data).digest())
		# The store deliberately excludes files touched in the last two seconds.
		time.sleep(2.1)

		def build(runner, rebuild, disabled=False):
			result = subprocess.run(runner + ['--json', './hash'], cwd=project,
			                        env=dict(environment, KAME_DIGEST_CACHE='0' if disabled else '1'),
			                        text=True, capture_output=True, timeout=20)
			assert result.returncode == 0, (result.stdout, result.stderr)
			assert (project / 'hash').read_text() == hashlib.sha256(data).hexdigest()
			events = [json.loads(line) for line in result.stdout.splitlines()]
			assert any(e['type'] == 'effect' for e in events) == rebuild, events

		build(command, True, disabled=True)
		assert not record.exists()
		# Both hosts share the build records too; only the digests are tested here.
		shutil.rmtree(project / '.kame')
		build([binary], True)
		assert record.read_bytes() == expected
		native_record = record.stat()
		shutil.rmtree(project / '.kame')
		build(command, True)
		assert record.stat().st_ino == native_record.st_ino
		record.write_bytes(b'truncated')
		shutil.rmtree(project / '.kame')
		build(command, True)
		assert record.read_bytes() == expected
		data = b'y' + data[1:]
		source.write_bytes(data)
		os.utime(source, ns=(stamp.st_atime_ns, stamp.st_mtime_ns))
		edited = source.stat()
		assert (edited.st_size, edited.st_mtime_ns) == (stamp.st_size, stamp.st_mtime_ns)
		# Test the identity comparison, not the recent-write bypass.
		time.sleep(2.1)
		build(command, True)


def main():
	root, backend, binary = sys.argv[1:4]
	part = sys.argv[4] if len(sys.argv) > 4 else 'all'
	if part not in ('all', 'values', 'watch', 'digest-store'):
		raise SystemExit('expected all, values, watch or digest-store')
	command = [binary] if backend == 'native' else ['node', os.environ.get('KAME_TEST_WASM_WRAPPER', str(Path(root) / 'dist/kame.js'))]
	environment = {key: value for key, value in os.environ.items() if not key.startswith('KAME_') or key == 'KAME_WASM'}
	if part == 'watch':
		check_watch(command, environment)
		print(f'{backend}: native data watch passed')
		return
	if part == 'digest-store':
		if backend != 'wasm' or sys.platform not in ('linux', 'darwin'):
			raise SystemExit('digest-store requires the wasm backend on Linux or macOS')
		check_digest_store(binary, command, environment)
		print('native-to-WASM digest reuse passed')
		return
	checks = 0
	with tempfile.TemporaryDirectory() as directory:
		project = Path(directory)
		def run(*args):
			return subprocess.run(command + list(args), cwd=project, env=environment, text=True, capture_output=True, timeout=20)
		def value(expression, expected, *flags):
			nonlocal checks
			result = run('do', 'run', '--print-result', *flags, '-c', expression)
			assert result.returncode == 0 and result.stdout.strip() == expected, (expression, result.stdout, result.stderr)
			checks += 1
		def values(samples, *flags):
			# Keep every vector, but pay CLI/WASM startup once for independent successes.
			nonlocal checks
			value('[' + ', '.join(expression for expression, _ in samples) + ']',
				'[' + ', '.join(expected for _, expected in samples) + ']', *flags)
			checks += len(samples) - 1
		def reject(expression, code='EXPR_INVALID', *flags):
			nonlocal checks
			result = run('do', 'run', *flags, '-c', expression)
			assert result.returncode == 1 and code in result.stderr, (expression, result.stdout, result.stderr)
			checks += 1
		expressions = [
			'(eq? (items {z: 1, a: {x: [2, nil]}}) [{key: "z", value: 1}, {key: "a", value: {x: [2, nil]}}])',
			'(eq? (items (put "z" nil {z: 1, a: 2})) [{key: "z", value: nil}, {key: "a", value: 2}])',
			'(eq? (items (put "a" 2 {z: 1})) [{key: "z", value: 1}, {key: "a", value: 2}])',
			'(eq? (merge ()) (parse-json "{}"))',
			'(eq? (items (merge {z: {x: 1}, a: 2} {z: {y: 3}, b: 4})) [{key: "z", value: {y: 3}}, {key: "a", value: 2}, {key: "b", value: 4}])',
			'(r => eq? [(get "x" (put "x" 2 r)), r.x] [2, 1]) {x: 1}',
			'(eq? (apply (get "value" (first (items {f: x => x}))) [42]) 42)',
			'(eq? (apply (get "f" (put "f" (x => 42) {f: x => x})) [0]) 42)',
			'(eq? (apply (get "f" (merge {f: x => x} {f: x => 42})) [0]) 42)',
			'(record? (parse-json "{}"))', '(list? [])', '(string? "")',
			'(not (record? []))', '(not (list? nil))', '(not (string? (pattern "{x:*}")))',
			'(not (string? {f: x => x}))', '(not (list? (x => x)))',
		]
		values([(expression, 'true') for expression in expressions])
		for expression in ['(items [])', '(put "x" 1 [])', '(put 0 2 {x: 1})', '(merge {x: 1} [])', '(items (parse-json "{\\"x\\":1,\\"x\\":2}"))', '(put "x" (x => x) (parse-json "{\\"x\\":1,\\"x\\":2}"))', '(merge (parse-json "{\\"x\\":1,\\"x\\":2}"))', '(digest "md5" "abc")', '(digest "sha1" 42)', '(digest nil "abc")']:
			reject(expression)
		for algorithm in ['sha1', 'sha256', 'sha512']:
			samples = []
			for text in ['', 'abc', 'é\u0000\n']:
				literal = '(parse-json ' + json.dumps(json.dumps(text)) + ')'
				samples.append((f'(digest "{algorithm}" {literal})', json.dumps(hashlib.new(algorithm, text.encode()).hexdigest())))
			for length in [0, 1, 55, 56, 63, 64, 65, 111, 112, 127, 128, 129, 10000, 1000000]:
				data = bytes((i * 37) % 256 for i in range(length))
				name = f'data-{length}'
				(project / name).write_bytes(data)
				samples.append((f'(digest "{algorithm}" (read ./{name}))', json.dumps(hashlib.new(algorithm, data).hexdigest())))
			values(samples, '--allow-read')
		(project / 'data').write_bytes(data)
		(project / 'anchor').write_text('anchor')
		value('(eq? (get "data" (put "data" (read ./data) {data: nil})) (read ./data))', 'true', '--allow-read')
		value('(not (string? (read ./data)))', 'true', '--allow-read')
		(project / 'Makefile.km').write_text('rule ./hash : ./anchor = digest "sha512" (read ./data)\n')
		for data in [b'A\x00\xff\n', b'B\x00\xff\n']:
			(project / 'data').write_bytes(data)
			result = run('./hash')
			assert result.returncode == 0, (result.stdout, result.stderr)
			assert (project / 'hash').read_text() == hashlib.sha512(data).hexdigest()
			checks += 1
		(project / 'one').write_text('equal')
		(project / 'two').write_text('equal')
		(project / 'sub').mkdir()
		os.symlink('one', project / 'link')
		os.symlink('absent', project / 'dangling')
		os.symlink('loop', project / 'loop')
		os.symlink('sub', project / 'dir-link')
		os.symlink('\ufeff../one', project / 'bom-link')
		os.symlink('x' * 600, project / 'long-link')
		for expression, expected in [
			('(get "link" (lstat ./link))', 'true'),
			('(get "link" (lstat ./one))', 'false'),
			('(get "dir" (lstat ./dir-link))', 'false'),
			('(get "dir" (stat ./dir-link))', 'true'),
			('(get "link" (lstat ./dangling))', 'true'),
			('(get "link" (lstat ./loop))', 'true'),
			('(readlink ./link)', '"one"'), ('(readlink ./dangling)', '"absent"'),
			('(readlink ./loop)', '"loop"'),
			('(readlink ./bom-link)', '"\ufeff../one"'),
			('(readlink ./long-link)', json.dumps('x' * 600)),
			('(readlink (resource "file://' + str(project / 'link') + '"))', '"one"'),
		]: value(expression, expected, '--allow-read')
		for expression in ['(readlink ./one)', '(readlink ./missing)', '(lstat ./missing)', '(stat ./dangling)']:
			reject(expression, 'FS_ERR', '--allow-read')
		os.symlink('../link', project / 'sub/inner')
		value('(readlink ./dir-link/inner)', '"../link"', '--allow-read')
		value('(get "link" (lstat (resource "file://' + str(project / 'link') + '")))', 'true', '--allow-read')
		for operation in ['lstat', 'readlink']:
			(project / 'Makefile.km').write_text(f'rule ${{{operation} ./link}}\n\ttouch forbidden\n')
			result = run('do', 'plan', '--json', './any')
			assert result.returncode == 1 and 'PHASE_INVALID' in result.stdout, (result.stdout, result.stderr)
			assert not (project / 'forbidden').exists()
			checks += 1
		(project / 'Makefile.km').write_text('task probe : ${if (get "link" (lstat ./dangling)) then [] else ["missing"]}\n')
		result = run('do', 'plan', '--json', 'probe')
		assert result.returncode == 0, (result.stdout, result.stderr)
		checks += 1
		reject('(readlink ./link)', 'CAP_DENIED')
		reject('(lstat ./link)', 'CAP_DENIED')
		os.symlink(b'\xff', os.fsencode(project / 'invalid-link'))
		reject('(readlink ./invalid-link)', 'FS_ERR', '--allow-read')
		(project / 'Makefile.km').write_text('task cached inspect : ./anchor\n\tprintf %s (readlink ./link) > seen\n\tprintf x >> runs\n')
		for target in ['one', 'one', 'two']:
			if target == 'two':
				(project / 'link').unlink()
				os.symlink(target, project / 'link')
			result = run('inspect')
			assert result.returncode == 0, (result.stdout, result.stderr)
			assert (project / 'seen').read_text() == target
		assert (project / 'runs').read_text() == 'xx', 'link target observation was not revalidated'
		checks += 1
	if backend == 'wasm' and sys.platform in ('linux', 'darwin'):
		check_digest_store(binary, command, environment)
		checks += 1
	if part == 'all':
		check_watch(command, environment)
		checks += 1
	print(f'{backend}: {checks} native data checks passed')


if __name__ == '__main__':
	main()

# EOF
