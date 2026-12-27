"""Measure native Kame rebuilds with a fixed edit and increasing graph size."""

import argparse
import json
import math
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import time


def timings(samples):
	values = sorted(samples)
	return {f'p{p}': round(values[math.ceil(p * len(values) / 100) - 1], 3)
		for p in (50, 95, 99) if p == 50 or len(values) >= (20 if p == 95 else 100)}


def executed(event):
	return (event['type'] == 'target-reason' and event['decision'] == 'execute'
		and event['resource']['kind'] == 'file')


def timeout(signum, frame):
	raise TimeoutError('watch cycle timed out')


def metadataCounts(trace, root):
	"""Count Linux newfstatat calls from one idle event to the next."""
	rows = []
	row = None
	with trace.open() as lines:
		for line in lines:
			if 'write(1, ' in line and 'watch-cycle-finished' in line:
				if row is not None:
					rows.append(row)
				row = dict(detection=0, directory=0, service=0)
				phase = 'detection'
			elif 'write(1, ' in line and 'watch-cycle-started' in line:
				phase = 'service'
			elif row is not None and ' newfstatat(' in line:
				row[phase] += 1
				if phase == 'detection' and f'"{root}",' in line:
					row['directory'] += 1
	return rows


def run(root, binary, size, shape, samples, warm, command, direct, pause):
	outputs = [f'./out{i}' for i in range(size)]
	targets = outputs[-1:] if shape == 'chain' else outputs
	rules = ['default : ' + ' '.join(targets)]
	for i, output in enumerate(outputs):
		if i and shape == 'chain':
			source = outputs[i-1]
		else:
			source = f'./in{i}' if shape == 'independent' else './in0'
			if i == 0 or shape == 'independent':
				(root / source).write_text('0')
		rules.append(f'{output} : {source} = text[read[{source}]]')
	(root / 'Kamefile').write_text('\n'.join(rules) + '\n')
	allFiles = {str(root / name) for name in outputs}
	changed = {str(root / outputs[0])} if shape == 'independent' else allFiles
	goals = targets if direct else ['default']
	args = [binary, '--json', *goals]

	def edit(value):
		(root / 'next').write_text(str(value))
		start = time.monotonic_ns()
		os.replace(root / 'next', root / 'in0')
		return start

	def verify(actual, expected, value):
		if actual != expected:
			raise RuntimeError(f'wrong rebuild set: {len(actual ^ expected)} differences')
		if (root / outputs[0]).read_text() != str(value) or (
			(root / outputs[-1]).read_text() != str(value if size == 1 or shape != 'independent' else 0)):
			raise RuntimeError(f'incorrect output at edit {value}')

	def build(expected, value):
		start = time.monotonic_ns()
		result = subprocess.run(args, cwd=root, stdout=subprocess.PIPE, timeout=180, check=True)
		elapsed = (time.monotonic_ns() - start) / 1e6
		events = map(json.loads, result.stdout.splitlines())
		verify({e['resource']['name'] for e in events if executed(e)}, expected, value)
		return elapsed

	cold = build(allFiles, 0)
	noops, edits = [], []
	for i in range(warm):
		noops.append(build(set(), i))
		edit(i + 1)
		edits.append(build(changed, i + 1))

	delays, service, total, cpu, rss = [], [], [], [], {}
	proc = subprocess.Popen([*command, binary, '--json', '--watch=0', *goals],
		cwd=root, stdout=subprocess.PIPE, start_new_session=True)
	sched = Path(f'/proc/{proc.pid}/schedstat')
	measureCpu = not command and sched.exists()
	try:
		for i in range(samples + 1):
			signal.alarm(30 if size <= 100 else 180)
			actual = set()
			started = None
			if i:
				if pause:
					time.sleep(pause / 1000)
				start = edit(warm + i)
			for line in proc.stdout:
				event = json.loads(line)
				if executed(event):
					actual.add(event['resource']['name'])
				if event['type'] == 'watch-cycle-started':
					started = time.monotonic_ns()
				if event['type'] == 'watch-idle':
					end = time.monotonic_ns()
					if measureCpu:
						used = int(sched.read_text().split()[0])
						if i:
							cpu.append((used - previous) / 1e6)
						previous = used
					if started is None or event['status'] != 'success' or event['cycle'] != i + 1:
						raise RuntimeError(event)
					verify(actual, changed if i else set(), warm + i)
					if i:
						delays.append((started-start)/1e6)
						service.append((end-started)/1e6)
						total.append((end-start)/1e6)
					break
			else:
				raise RuntimeError(f'watch exited at edit {i}')
			signal.alarm(0)
			stat = Path(f'/proc/{proc.pid}/status')
			if not command and i in (0, samples//2, samples) and stat.exists():
				for row in stat.read_text().splitlines():
					if row.startswith('VmRSS:'):
						rss[i] = int(row.split()[1])
	finally:
		signal.alarm(0)
		if proc.poll() is None:
			os.killpg(proc.pid, signal.SIGINT)
		try:
			tail, _ = proc.communicate(timeout=10)
		except subprocess.TimeoutExpired:
			os.killpg(proc.pid, signal.SIGKILL)
			proc.wait()
			raise RuntimeError(f'watch did not stop after {i} edits')
	if any(event['type'] == 'watch-cycle-started' for event in map(json.loads, tail.splitlines())):
		raise RuntimeError(f'unexpected events after last edit: {tail[:200]!r}')
	if proc.returncode not in (130, -signal.SIGINT):
		raise RuntimeError(f'watch exit {proc.returncode}')
	return dict(shape=shape, direct=direct, pause_ms=pause, outputs=size, samples=samples, warm=warm, cold_ms=round(cold, 3),
		noop_ms=timings(noops), edit_ms=timings(edits), detection_ms=timings(delays),
		service_ms=timings(service), total_ms=timings(total), rss_KiB=rss,
		main_thread_cpu_ms=timings(cpu) if cpu else None)


if __name__ == '__main__':
	parser = argparse.ArgumentParser(description=__doc__)
	parser.add_argument('--native', type=Path, default=Path('dist/kame'))
	parser.add_argument('--sizes', nargs='+', type=int, default=[10, 100, 1000])
	parser.add_argument('--shape', choices=['independent', 'fanout', 'chain'], default='independent')
	parser.add_argument('--samples', type=int, default=20)
	parser.add_argument('--warm', type=int, default=3)
	parser.add_argument('--direct', action='store_true', help='request outputs without the aggregate default task')
	parser.add_argument('--pause', type=int, default=0, help='milliseconds between idle and the next edit')
	parser.add_argument('--trace', type=Path, help='strace a single watch run; timings are distorted')
	options = parser.parse_args()
	if min(*options.sizes, options.samples, options.warm) < 1 or options.pause < 0:
		parser.error('counts must be positive and pause nonnegative')
	command = []
	if options.trace:
		if len(options.sizes) != 1:
			parser.error('trace requires one size')
		if options.trace.exists() or options.trace.is_symlink():
			parser.error('choose a new trace file')
		command = ['strace', '-ttt', '-s', '120', '-e', 'trace=%file,write', '-o', options.trace.resolve()]
	signal.signal(signal.SIGALRM, timeout)
	for size in options.sizes:
		with tempfile.TemporaryDirectory(prefix='kame-incremental-') as tmp:
			root = Path(tmp).resolve()
			result = run(root, options.native.resolve(), size, options.shape, options.samples,
				options.warm, command, options.direct, options.pause)
			if options.trace:
				counts = metadataCounts(options.trace, root)
				if len(counts) != options.samples:
					raise RuntimeError('missing cycle boundaries in trace')
				result['newfstatat'] = counts
			print(json.dumps(result), flush=True)

# EOF
