"""Native source reload and input invalidation during an active recipe."""
import json
import os
from pathlib import Path
import select
import signal
import subprocess
import sys
import tempfile
import time

runner = sys.argv[1:]
cases = 0

def wait_for(process, predicate, error, label):
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        assert process.poll() is None, (label, process.returncode, error.read_text())
        if predicate():
            return
        time.sleep(.025)
    raise AssertionError((label, error.read_text()))

def read(path):
    return path.read_text() if path.exists() else ''

def read_live_events(path):
    # A running CLI may be partway through a record (or a UTF-8 character).
    # Only newline-terminated records are ready; malformed complete lines fail.
    return [json.loads(line) for line in path.read_bytes().split(b'\n')[:-1] if line]

def stop(process):
    process.send_signal(signal.SIGINT)
    try:
        assert process.wait(timeout=5) == 130, process.returncode
    except BaseException:
        process.kill()
        process.wait()
        raise

with tempfile.TemporaryDirectory(prefix='kame-watch-chain-') as directory:
    project = Path(directory)
    (project / 'Kamefile').write_text(
        'default : ./out2\n'
        './out0 : ./input = text[read[./input]]\n'
        './out1 : ./out0 = text[read[./out0]]\n'
        './out2 : ./out1 ./suffix = "${text[read[./out1]]}${text[read[./suffix]]}"\n')
    source = project / 'input'
    source.write_text('first')
    (project / 'suffix').write_text('')
    subprocess.run([*runner, '-C', directory, 'default'], check=True, capture_output=True, timeout=15)
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--json', '--watch=0', 'default'],
                                   stdout=stdout, stderr=stderr)
        try:
            def idleCount():
                return sum(e['type'] == 'watch-idle' for e in read_live_events(project / 'stdout'))
            wait_for(process, lambda: idleCount() == 1, error, 'warm chain ready')
            for cycle, value in enumerate(('second', 'third', 'fourth'), 2):
                (project / 'next').write_text(value)
                os.replace(project / 'next', source)
                wait_for(process, lambda: idleCount() == cycle and read(project / 'out2') == value,
                         error, 'chain update ' + value)
            # The retained producer of out1 will not emit a new completion.
            (project / 'suffix').write_text('!')
            wait_for(process, lambda: idleCount() == 5 and read(project / 'out2') == 'fourth!',
                     error, 'chain with retained producer')
            cases += 1
        finally:
            stop(process)

for nested in (False, True):
    for malformed in (False, True):
        with tempfile.TemporaryDirectory(prefix='kame-watch-module-repair-') as directory:
            project = Path(directory)
            (project / 'Makefile.km').write_text('helpers = import[./main.kash]\nchosen :\n\twrite![./output helpers.value]\n')
            if nested:
                (project / 'main.kash').write_text('include ./helper.kash\nvalue = helper\nexport value\n')
            broken = project / ('helper.kash' if nested else 'main.kash')
            if malformed:
                broken.write_text('value = (\n')
            error = project / 'stderr'
            with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
                process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
                try:
                    code = 'PARSE_ERR' if malformed else 'FS_ERR'
                    wait_for(process, lambda: code in error.read_text() and 'waiting for changes' in error.read_text(), error, 'failed module source watch readiness')
                    broken.write_text('helper = "recovered"\n' if nested else 'value = "recovered"\nexport value\n')
                    wait_for(process, lambda: read(project / 'output') == 'recovered', error, 'module source repair without build source edit')
                    cases += 1
                finally:
                    stop(process)
            assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-module-') as directory:
    project = Path(directory)
    (project / 'input').write_text('input')
    (project / 'Makefile.km').write_text('helpers = import[./main.kash]\n./output : ./input\n\twrite![./output helpers.value]\n')
    (project / 'main.kash').write_text('include ./helper.kash\nvalue = helper\nexport value\n')
    helper = project / 'helper.kash'
    helper.write_text('helper = "alpha"\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', './output'], stdout=stdout, stderr=stderr)
        try:
            output = project / 'output'
            wait_for(process, lambda: read(output) == 'alpha', error, 'module watch initial build')
            stamp = helper.stat()
            helper.write_text('helper = "bravo"\n')
            os.utime(helper, ns=(stamp.st_atime_ns, stamp.st_mtime_ns))
            wait_for(process, lambda: read(output) == 'bravo', error, 'module watch reached helper edit')
            cases += 1
        finally:
            stop(process)

if os.name != 'nt':  # Angle brackets are valid POSIX filename bytes, not Windows names.
    with tempfile.TemporaryDirectory(prefix='kame-watch-source-kind-') as directory:
        project = Path(directory)
        (project / 'Makefile.km').write_text('include ./<command>\nchosen : ; {shell = "sh"}\n\tprintf %s @{MARK} >> source-log\n')
        included = project / '<command>'
        included.write_text('MARK = "alpha"\n')
        error = project / 'stderr'
        with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
            # Use actual cwd, not -C: the canonical child name must be exactly
            # <command>, formerly confused with the inline-source display label.
            process = subprocess.Popen([*runner, '--watch', 'chosen'], cwd=directory, stdout=stdout, stderr=stderr)
            try:
                log = project / 'source-log'
                wait_for(process, lambda: read(log) == 'alpha', error, 'file-backed pseudo-label initial build')
                stamp = included.stat()
                included.write_text('MARK = "bravo"\n')
                os.utime(included, ns=(stamp.st_atime_ns, stamp.st_mtime_ns))
                wait_for(process, lambda: read(log) == 'alphabravo', error, 'file-backed pseudo-label source watch')
                cases += 1
            finally:
                stop(process)
        assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-') as directory:
    project = Path(directory)
    source = project / 'Makefile.km'
    included = project / 'values.km'
    source.write_text('include ./values.km\nchosen : ; {shell = "sh"}\n\tprintf %s @{MARK} >> source-log\n')
    included.write_text('MARK = "alpha"\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
        try:
            log = project / 'source-log'
            wait_for(process, lambda: read(log) == 'alpha', error, 'initial source build')
            stamp = included.stat()
            included.write_text('MARK = "bravo"\n')
            os.utime(included, ns=(stamp.st_atime_ns, stamp.st_mtime_ns))
            wait_for(process, lambda: read(log) == 'alphabravo', error, 'preserved-mtime included source reload')
            cases += 1
            included.write_text('MARK = (\n')
            wait_for(process, lambda: 'PARSE_ERR' in error.read_text(), error, 'malformed include diagnostic')
            included.write_text('MARK = "gamma"\n')
            wait_for(process, lambda: read(log) == 'alphabravogamma', error, 'recovery after source repair')
            cases += 1
            source.write_text('include ./values.km\nchosen : added ; {shell = "sh"}\n\tprintf %s @{MARK} >> source-log\nadded :\n\t$ printf dependency >> source-log\n')
            wait_for(process, lambda: read(log) == 'alphabravogammadependencygamma', error, 'changed source graph')
            cases += 1
            replacement = project / 'replacement.km'
            replacement.write_text('MARK = "delta"\n')
            source.write_text(source.read_text().replace('./values.km', './replacement.km'))
            wait_for(process, lambda: read(log).endswith('dependencydelta'), error, 'replacement include active')
            offset = len(error.read_text())
            included.write_text('MARK = "obsolete"\n')
            replacement.write_text('MARK = "epsilon"\n')
            wait_for(process, lambda: read(log).endswith('dependencyepsilon'), error, 'replacement include edit')
            assert f'change queued: {included}' not in error.read_text()[offset:], 'obsolete include remained watched'
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-generated-') as directory:
    project = Path(directory)
    source = project / 'Makefile.km'
    values = project / 'modules.km'
    source.write_text('include ./modules.km\nmake-task[name] = ${name} :\n\t$ touch generated-$name\ngenerate map[make-task MODULES]\nchosen : ${MODULES}\n\t$ printf x >> runs\n')
    values.write_text('MODULES = ["alpha"]\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: (project / 'generated-alpha').exists() and read(project / 'runs') == 'x', error, 'initial generated target set')
            values.write_text('MODULES = ["beta"]\n')
            wait_for(process, lambda: (project / 'generated-beta').exists() and read(project / 'runs') == 'xx', error, 'generated target set replacement after include change')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-input-warning-') as directory:
    project = Path(directory)
    (project / 'input').write_text('before')
    (project / 'Makefile.km').write_text('./output : ./input ; {shell = "sh"}\n\tcp @{inputs[0]} ./snapshot; touch ready; while [ ! -e release ]; do sleep .01; done; cp ./snapshot @{outputs[0]}\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--json', './output'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: (project / 'ready').exists(), error, 'one-shot input read handshake')
            (project / 'input').write_text('after')
            (project / 'release').touch()
            assert process.wait(timeout=8) == 0, error.read_text()
        finally:
            if process.poll() is None:
                process.kill()
                process.wait()
    events = [json.loads(line) for line in (project / 'stdout').read_text().splitlines() if line]
    warnings = [event for event in events if event.get('type') == 'input-warning']
    assert len(warnings) == 1, events
    assert warnings[0]['diagnostic']['code'] == 'INPUT_UNSTABLE', warnings
    assert 'input' in warnings[0]['diagnostic']['message'] and 'run the build again' in warnings[0]['diagnostic']['message'], warnings
    assert read(project / 'output') == 'before' and error.read_text() == ''
    for record_root in (project / '.kame' / 'cache' / 'file-context',):
        assert not any(path.is_file() and path.stat().st_size == 0 for path in record_root.glob('*')), ('suspect cache record was left as an empty file', record_root)
    (project / 'input').write_text('before')
    for shouldExecute in (True, False):
        result = subprocess.run([*runner, '-C', directory, '--json', './output'], text=True, capture_output=True, timeout=8)
        assert result.returncode == 0 and result.stderr == '', result
        events = [json.loads(line) for line in result.stdout.splitlines() if line]
        assert any(event.get('type') == 'process-started' for event in events) == shouldExecute, events
        assert not any(event.get('type') == 'input-warning' for event in events), events
    cases += 1

with tempfile.TemporaryDirectory(prefix='kame-watch-busy-') as directory:
    project = Path(directory)
    (project / 'input').write_text('before')
    (project / 'Makefile.km').write_text('./output : ./input ; {shell = "sh"}\n\tcp @{inputs[0]} ./snapshot; touch ready; while [ ! -e release ]; do sleep .01; done; cp ./snapshot @{outputs[0]}; printf x >> runs\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', './output'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: (project / 'ready').exists(), error, 'recipe read handshake')
            (project / 'input').write_text('after')
            # Give the 200 ms scanner an opportunity while the recipe is blocked.
            time.sleep(.35)
            (project / 'release').touch()
            wait_for(process, lambda: read(project / 'output') == 'after' and read(project / 'runs') == 'xx', error, 'invalidation after newer output publication')
            wait_for(process, lambda: 'INPUT_UNSTABLE' in error.read_text(), error, 'consolidated input-change warning')
            assert error.read_text().count('INPUT_UNSTABLE') == 1 and 'a rebuild is queued' in error.read_text(), error.read_text()
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-debounce-') as directory:
    project = Path(directory)
    (project / 'input').write_text('before')
    (project / 'Makefile.km').write_text('./output : ./input ; {shell = "sh"}\n\tprintf x >> runs; cp @{inputs[0]} @{outputs[0]}\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch=300', './output'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: read(project / 'output') == 'before' and read(project / 'runs') == 'x', error, 'initial debounced watch build')
            (project / 'input').write_text('middle')
            time.sleep(.08)
            (project / 'input').write_text('after')
            wait_for(process, lambda: read(project / 'output') == 'after' and read(project / 'runs') == 'xx', error, 'coalesced input changes')
            time.sleep(.4)
            assert read(project / 'runs') == 'xx', 'change burst triggered more than one rebuild'
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-cancel-change-') as directory:
    project = Path(directory)
    (project / 'input').write_text('before')
    (project / 'Makefile.km').write_text(
        './output : ./input ; {shell = "sh"}\n'
        '\tprintf x >> runs; if [ ! -e started ]; then touch started; sleep 60 & echo $! > child-pid; wait; fi; cp @{inputs[0]} @{outputs[0]}\n'
    )
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch=200', '--cancel', '--json', './output'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: (project / 'started').exists() and (project / 'child-pid').exists(), error, 'cancel-on-change recipe start')
            child_pid = int((project / 'child-pid').read_text())
            (project / 'input').write_text('after')
            def replacement_finished():
                if read(project / 'output') != 'after' or read(project / 'runs') != 'xx':
                    return False
                events = read_live_events(project / 'stdout')
                statuses = [event['status'] for event in events if event.get('type') == 'watch-cycle-finished']
                return statuses == ['cancelled', 'success']

            wait_for(process, replacement_finished, error, 'cancelled recipe restarted with latest input')
            events = read_live_events(project / 'stdout')
            warnings = [event for event in events if event.get('type') == 'input-warning']
            assert len(warnings) == 1 and warnings[0]['diagnostic']['code'] == 'INPUT_CHANGE_CANCELLED', warnings
            assert 'input' in warnings[0]['diagnostic']['message'], warnings
            deadline = time.monotonic() + 3
            while time.monotonic() < deadline:
                try:
                    os.kill(child_pid, 0)
                except ProcessLookupError:
                    break
                time.sleep(.025)
            else:
                raise AssertionError(f'cancel-on-change left child process {child_pid} alive')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-cancel-async-') as directory:
    project = Path(directory)
    (project / 'input').write_text('before')
    (project / 'Makefile.km').write_text(
        './output : ./input\n'
        '\t$ /bin/sh -c "printf x >> runs; if [ ! -e started ]; then echo \\$\\$ > child-pid; touch started; exec sleep 60; fi" &\n'
        '\t$ /bin/cp ./input ./output\n'
    )
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch=200', '--cancel', '--json', './output'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: (project / 'started').exists(), error, 'async watch recipe start')
            child_pid = int((project / 'child-pid').read_text())
            (project / 'input').write_text('after')

            def async_restarted():
                if read(project / 'output') != 'after' or read(project / 'runs') != 'xx':
                    return False
                events = read_live_events(project / 'stdout')
                return [event['status'] for event in events if event.get('type') == 'watch-cycle-finished'] == ['cancelled', 'success']

            wait_for(process, async_restarted, error, 'cancelled async recipe restarted with latest input')
            try:
                os.kill(child_pid, 0)
            except ProcessLookupError:
                pass
            else:
                raise AssertionError(f'cancel-on-change left async process {child_pid} alive')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-cancel-tasks-') as directory:
    project = Path(directory)
    (project / 'input').write_text('before')
    (project / 'Makefile.km').write_text(
        'A : ./input\n\twrite![./observed read[./input]]\n'
        'B :\n\tsh!["printf x >> runs; if [ ! -e started ]; then touch started; sleep 60; fi"]\n'
    )
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch=200', '--cancel', '--json', '-j', '2', 'A', 'B'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: read(project / 'observed') == 'before' and (project / 'started').exists(), error, 'watch task roots started')
            (project / 'input').write_text('after')

            def tasks_restarted():
                if read(project / 'observed') != 'after' or read(project / 'runs') != 'xx':
                    return False
                events = read_live_events(project / 'stdout')
                return [event['status'] for event in events if event.get('type') == 'watch-cycle-finished'] == ['cancelled', 'success']

            wait_for(process, tasks_restarted, error, 'cancelled tasks restart with fresh inputs')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-glob-') as directory:
    project = Path(directory)
    (project / 'inputs').mkdir()
    (project / 'inputs/a.txt').write_text('a')
    (project / 'Makefile.km').write_text('./joined : ./inputs/*.txt\n\t$ cat $inputs > $outputs[0]\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', './joined'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: read(project / 'joined') == 'a', error, 'initial glob build')
            (project / 'inputs/b.txt').write_text('b')
            wait_for(process, lambda: read(project / 'joined') == 'ab', error, 'glob membership invalidation')
            (project / 'inputs/b.txt').unlink()
            wait_for(process, lambda: read(project / 'joined') == 'a', error, 'removed glob member invalidation')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-missing-source-') as directory:
    project = Path(directory)
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: 'BUILD_NO_SOURCE' in error.read_text() and 'waiting for changes' in error.read_text(), error, 'missing source diagnostic and watch readiness')
            (project / 'Makefile.km').write_text('chosen :\n\t$ printf appeared > source-created\n')
            wait_for(process, lambda: read(project / 'source-created') == 'appeared', error, 'creation of discovered source')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-optional-include-') as directory:
    project = Path(directory)
    (project / 'Makefile.km').write_text('include? ./optional.km\nchosen : configured\n\t$ printf chosen >> watch-log\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: 'REF_MISSING' in error.read_text(), error, 'missing optional include dependency')
            (project / 'optional.km').write_text('configured :\n\t$ printf configured >> watch-log\n')
            wait_for(process, lambda: read(project / 'watch-log') == 'configuredchosen', error, 'optional include creation and root recovery')
            time.sleep(.5)
            assert read(project / 'watch-log') == 'configuredchosen', 'idle watcher repeated settled tasks'
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-obsolete-input-') as directory:
    project = Path(directory)
    old_input = project / 'old'
    new_input = project / 'new'
    output = project / 'joined'
    runs = project / 'runs'
    old_input.write_text('old')
    source = project / 'Makefile.km'
    source.write_text('./joined : ./old ; {shell = "sh"}\n\tcat @{inputs[0]} > @{outputs[0]}; printf x >> runs\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', './joined'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: read(output) == 'old' and read(runs) == 'x', error, 'initial observed input')
            source.write_text('./joined : ./new ; {shell = "sh"}\n\tcat @{inputs[0]} > @{outputs[0]}; printf x >> runs\n')
            new_input.write_text('new')
            wait_for(process, lambda: read(output) == 'new' and read(runs) == 'xx', error, 'replacement input graph')
            old_input.write_text('obsolete')
            time.sleep(.5)
            assert read(output) == 'new' and read(runs) == 'xx', 'obsolete input subscription triggered work'
            new_input.write_text('current')
            wait_for(process, lambda: read(output) == 'current' and read(runs) == 'xxx', error, 'current input subscription remains active')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-shared-roots-') as directory:
    project = Path(directory)
    (project / 'Makefile.km').write_text('shared :\n\t$ printf s >> shared-log\nalpha : shared\n\t$ printf a > alpha-out\nbeta : shared\n\t$ printf b > beta-out\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'alpha', 'beta'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: read(project / 'alpha-out') == 'a' and read(project / 'beta-out') == 'b', error, 'shared prerequisite roots')
            assert read(project / 'shared-log') == 's', 'shared prerequisite ran more than once'
            time.sleep(.5)
            assert read(project / 'shared-log') == 's', 'idle shared roots repeated prerequisite work'
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-scoped-env-') as directory:
    project = Path(directory)
    (project / 'input').write_text('first')
    source = project / 'Makefile.km'
    source.write_text('chosen : ./input ; {shell = "sh", env = {WATCH_SCOPED = "scoped"}}\n\tprintf %s "$WATCH_SCOPED" >> watch-log\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--env', 'WATCH_SCOPED=invocation', '--watch', 'chosen'], stdout=stdout, stderr=stderr)
        try:
            log = project / 'watch-log'
            wait_for(process, lambda: read(log) == 'scoped', error, 'initial scoped environment')
            (project / 'input').write_text('second')
            wait_for(process, lambda: read(log) == 'scopedscoped', error, 'scoped environment after input invalidation')
            source.write_text('chosen : ./input ; {shell = "sh", env = {WATCH_SCOPED = "scoped"}}\n\tprintf %s "$WATCH_SCOPED" >> watch-log; : # source reload\n')
            wait_for(process, lambda: read(log) == 'scopedscopedscoped', error, 'scoped environment after source reload')
            (project / 'input').write_text('third')
            wait_for(process, lambda: read(log) == 'scopedscopedscopedscoped', error, 'scoped environment after reloaded graph invalidation')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-active-cancel-') as directory:
    project = Path(directory)
    (project / 'Makefile.km').write_text('chosen : ; {shell = "sh"}\n\tsleep 60 & echo $! > child-pid; touch ready; wait\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: (project / 'ready').exists() and (project / 'child-pid').exists(), error, 'active watcher child start')
            child_pid = int((project / 'child-pid').read_text())
            stop(process)
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                try:
                    os.kill(child_pid, 0)
                except ProcessLookupError:
                    break
                time.sleep(.025)
            else:
                raise AssertionError(f'watch cancellation left child process {child_pid} alive')
            cases += 1
        finally:
            if process.poll() is None:
                stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-output-pressure-') as directory:
    project = Path(directory)
    (project / 'emit.py').write_text("import os,pathlib\npathlib.Path('ready').touch()\nfor _ in range(128): os.write(1,b'Z'*65536)\npathlib.Path('done').touch()\n")
    (project / 'Makefile.km').write_text('chosen :\n\t$ python3 emit.py\n')
    error = project / 'stderr'
    with error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=subprocess.PIPE, stderr=stderr)
        try:
            wait_for(process, lambda: (project / 'ready').exists(), error, 'watch producer readiness')
            time.sleep(.5)
            assert not (project / 'done').exists(), 'watch producer outran an unread public pipe'
            total = 0
            deadline = time.monotonic() + 15
            expected = 8 * 1024 * 1024
            while total < expected:
                remaining = deadline - time.monotonic()
                assert remaining > 0 and select.select([process.stdout], [], [], remaining)[0], 'watch output drain stalled'
                chunk = os.read(process.stdout.fileno(), 65536)
                assert chunk, 'watch output closed before all bytes were drained'
                total += chunk.count(b'Z')
            assert total == expected, f'watch output byte count = {total}'
            wait_for(process, lambda: (project / 'done').exists(), error, 'watch producer resumes after drain')
            cases += 1
        finally:
            if process.poll() is None:
                stop(process)
            process.stdout.close()
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-root-repair-') as directory:
    project = Path(directory)
    (project / 'Makefile.km').write_text('MARK = text[read[./input]]\nchosen : ; {shell = "sh"}\n\tprintf %s @{MARK} >> watch-log\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: 'FS_ERR' in error.read_text(), error, 'failed root with missing input')
            (project / 'input').write_text('recovered')
            wait_for(process, lambda: read(project / 'watch-log') == 'recovered', error, 'root recovery after input repair')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-grants-') as directory:
    project = Path(directory)
    source = project / 'Makefile.km'
    secret = project / 'secret'
    other = project / 'other'
    secret.write_text('first')
    source.write_text('MARK = text[read[./secret]]\nchosen : ./secret ; {shell = "sh"}\n\tprintf %s @{MARK} >> watch-log\n')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
        try:
            log = project / 'watch-log'
            wait_for(process, lambda: read(log) == 'first', error, 'granted initial read')
            secret.write_text('second')
            wait_for(process, lambda: read(log) == 'firstsecond', error, 'granted input invalidation')
            source.write_text('MARK = text[read[../secret]]\nchosen : ./secret ; {shell = "sh"}\n\tprintf %s @{MARK} >> watch-log\n')
            wait_for(process, lambda: 'CAP_DENIED' in error.read_text(), error, 'denied read after source reload')
            assert read(log) == 'firstsecond', 'denied read ran the recipe'
            other.write_text('third')
            source.write_text('MARK = text[read[./other]]\nchosen : ./secret ; {shell = "sh"}\n\tprintf %s @{MARK} >> watch-log\n')
            wait_for(process, lambda: read(log) == 'firstsecondthird', error, 'grant preserved after source reload')
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-siblings-') as directory:
    project = Path(directory)
    (project / 'variable').write_text('A1')
    (project / 'constant').write_text('B')
    (project / 'Makefile.km').write_text('''SHELL = kash
default : ./consumeA ./consumeB
./A ./B : ./variable ./constant
	$ cp ./variable $outputs[0]
	$ cp ./constant ./B
./consumeA : ./A
	$ cp $inputs[0] $outputs[0]
	$ printf x >> consumeA.log
./consumeB : ./B
	$ cp $inputs[0] $outputs[0]
	$ printf x >> consumeB.log
''')
    error = project / 'stderr'
    with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
        process = subprocess.Popen([*runner, '-C', directory, '--watch', 'default'], stdout=stdout, stderr=stderr)
        try:
            wait_for(process, lambda: read(project / 'consumeA.log') == 'x' and read(project / 'consumeB.log') == 'x', error, 'initial sibling consumers')
            wait_for(process, lambda: error.read_text().count('last cycle success') >= 1, error, 'initial sibling input validation')
            (project / 'variable').write_text('A2')
            wait_for(process, lambda: read(project / 'consumeA.log') == 'xx', error, 'changed sibling consumer')
            wait_for(process, lambda: error.read_text().count('last cycle success') >= 2, error, 'changed sibling input validation')
            assert read(project / 'consumeB.log') == 'x', error.read_text()
            # A second edit catches inconsistent first-generation acceptance.
            (project / 'variable').write_text('A3')
            wait_for(process, lambda: read(project / 'consumeA.log') == 'xxx', error, 'second sibling edit')
            wait_for(process, lambda: error.read_text().count('last cycle success') >= 3, error, 'second sibling input validation')
            assert read(project / 'consumeB.log') == 'x', error.read_text()
            (project / 'constant').write_text('B2')
            wait_for(process, lambda: read(project / 'consumeB.log') == 'xx', error, 'other sibling consumer')
            assert read(project / 'consumeA.log') == 'xxx', error.read_text()
            cases += 1
        finally:
            stop(process)
    assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-preserved-input-') as directory:
	project = Path(directory)
	input_file = project / 'input'
	input_file.write_text('alpha')
	(project / 'Makefile.km').write_text('chosen : ./input\n\t$ cat $inputs[0] > copy; $ printf x >> runs\n')
	error = project / 'stderr'
	with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
		process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
		try:
			wait_for(process, lambda: read(project / 'copy') == 'alpha', error, 'initial cached input')
			time.sleep(.5)
			stamp = input_file.stat()
			input_file.write_text('bravo')
			os.utime(input_file, ns=(stamp.st_atime_ns, stamp.st_mtime_ns))
			wait_for(process, lambda: read(project / 'copy') == 'bravo', error, 'same-size preserved-mtime input edit')
			time.sleep(.5)
			replacement = project / 'replacement'
			replacement.write_text('delta')
			os.utime(replacement, ns=(stamp.st_atime_ns, stamp.st_mtime_ns))
			os.replace(replacement, input_file)
			wait_for(process, lambda: read(project / 'copy') == 'delta', error, 'preserved-mtime inode replacement')
			time.sleep(.5)
			target = project / 'target'
			target.write_text('echo!')
			input_file.unlink()
			input_file.symlink_to(target.name)
			wait_for(process, lambda: read(project / 'copy') == 'echo!', error, 'replacement symlink')
			time.sleep(.5)
			stamp = target.stat()
			target.write_text('foxt!')
			os.utime(target, ns=(stamp.st_atime_ns, stamp.st_mtime_ns))
			wait_for(process, lambda: read(project / 'copy') == 'foxt!', error, 'preserved-mtime symlink target edit')
			time.sleep(.5)
			target.unlink()
			wait_for(process, lambda: 'TGT_NO_RULE' in error.read_text(), error, 'cached input removal')
			target.write_text('again')
			wait_for(process, lambda: read(project / 'copy') == 'again', error, 'cached input recreation')
			cases += 1
		finally:
			stop(process)
	assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-cached-metadata-') as directory:
	project = Path(directory)
	input_file = project / 'input'
	input_file.write_text('unchanged')
	input_file.chmod(0o600)
	(project / 'Makefile.km').write_text('MODE = get["mode" stat[./input]]\nchosen : ; {shell = "sh"}\n\tprintf %s @{MODE} > mode; printf x >> runs\n')
	error = project / 'stderr'
	with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
		process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
		try:
			wait_for(process, lambda: read(project / 'runs') == 'x', error, 'initial metadata observation')
			time.sleep(.5)
			before = read(project / 'mode')
			runs = read(project / 'runs')
			input_file.chmod(0o644)
			wait_for(process, lambda: read(project / 'mode') != before and len(read(project / 'runs')) > len(runs), error, 'cached metadata-only change')
			# Neither symlink target exists: only the no-follow view can change.
			link = project / 'link'
			link.symlink_to('absent')
			(project / 'Makefile.km').write_text('LINK = readlink[./link]\nchosen : ; {shell = "sh"}\n\tprintf %s @{LINK} > seen\n')
			wait_for(process, lambda: read(project / 'seen') == 'absent', error, 'initial dangling symlink observation')
			time.sleep(.5)
			link.unlink()
			link.symlink_to('other-absent')
			wait_for(process, lambda: read(project / 'seen') == 'other-absent', error, 'cached dangling symlink retarget')
			cases += 1
		finally:
			stop(process)
	assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

# Linux exposes actual read volume: gate repeated file reads, not wall-clock CPU.
if sys.platform == 'linux':
	with tempfile.TemporaryDirectory(prefix='kame-watch-large-tool-') as directory:
		project = Path(directory)
		tool = project / 'tool'
		# Keep tool bytes within the WASM instance's 8 MiB arena, including copies.
		binary = b'#!/bin/sh\ntouch ready\nsleep 60\n#'
		size = 1024 * 1024
		tool.write_bytes(binary + b'x' * (size - len(binary)))
		tool.chmod(0o755)
		(project / 'Makefile.km').write_text('SHELL = kash\nserver :\n\t$ ./tool\n')
		error = project / 'stderr'
		with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
			process = subprocess.Popen([*runner, '-C', directory, '--watch', 'server'], stdout=stdout, stderr=stderr)
			try:
				wait_for(process, lambda: (project / 'ready').exists(), error, 'large executable recipe readiness')
				time.sleep(1)
				io = Path(f'/proc/{process.pid}/io')
				before = int(io.read_text().split('rchar: ')[1].splitlines()[0])
				time.sleep(1)
				after = int(io.read_text().split('rchar: ')[1].splitlines()[0])
				assert after - before < size, f'unchanged executable reread {after - before} bytes'
				# Replace a running executable safely; its change queues until exit.
				stamp = tool.stat()
				replacement = project / 'replacement'
				replacement.write_bytes(binary + b'x' * (size - len(binary) - 1) + b'y')
				replacement.chmod(0o755)
				os.utime(replacement, ns=(stamp.st_atime_ns, stamp.st_mtime_ns))
				os.replace(replacement, tool)
				wait_for(process, lambda: f'change queued: {tool}' in error.read_text(), error, 'large executable replacement while busy')
				cases += 1
			finally:
				if process.poll() is None:
					stop(process)
		assert 'AddressSanitizer' not in error.read_text() and 'runtime error:' not in error.read_text(), error.read_text()

with tempfile.TemporaryDirectory(prefix='kame-watch-notification-tree-') as directory:
	project = Path(directory)
	(project / 'src').mkdir()
	(project / 'src' / 'first.txt').write_text('first')
	(project / 'Makefile.km').write_text('chosen : ./src/**/*.txt\n\t$ cat $inputs > joined; $ printf x >> runs\n')
	error = project / 'stderr'
	with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
		process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
		try:
			wait_for(process, lambda: read(project / 'joined') == 'first', error, 'initial recursive glob')
			nested = project / 'src' / 'new' / 'nested'
			nested.mkdir(parents=True)
			(nested / 'second.txt').write_text('second')
			wait_for(process, lambda: 'second' in read(project / 'joined'), error, 'new recursive glob directories')
			(nested / 'second.txt').write_text('edited')
			wait_for(process, lambda: 'edited' in read(project / 'joined'), error, 'subscription in new subtree')
			time.sleep(.5)
			before = read(project / 'runs')
			(nested / 'second.txt').write_text('edited')
			time.sleep(.5)
			assert read(project / 'runs') == before, 'unchanged bytes triggered a rebuild'
			(project / 'src').rename(project / 'old-src')
			(project / 'src').mkdir()
			(project / 'src' / 'replacement.txt').write_text('replacement')
			wait_for(process, lambda: read(project / 'joined') == 'replacement', error, 'glob root replacement')
			(project / 'src' / 'replacement.txt').write_text('rebound')
			wait_for(process, lambda: read(project / 'joined') == 'rebound', error, 'rebound root subscription')
			cases += 1
		finally:
			stop(process)

with tempfile.TemporaryDirectory(prefix='kame-watch-notification-missing-') as directory:
	project = Path(directory)
	(project / 'Makefile.km').write_text('chosen : ./missing/nested/input\n\t$ cat $inputs[0] > copy\n')
	error = project / 'stderr'
	with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
		process = subprocess.Popen([*runner, '-C', directory, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
		try:
			wait_for(process, lambda: 'waiting for changes' in error.read_text(), error, 'missing ancestor readiness')
			(project / 'missing' / 'nested').mkdir(parents=True)
			(project / 'missing' / 'nested' / 'input').write_text('created')
			wait_for(process, lambda: read(project / 'copy') == 'created', error, 'missing ancestor creation')
			(project / 'missing' / 'nested' / 'input').write_text('updated')
			wait_for(process, lambda: read(project / 'copy') == 'updated', error, 'advanced ancestor subscription')
			cases += 1
		finally:
			stop(process)

with tempfile.TemporaryDirectory(prefix='kame-watch-notification-link-') as directory:
	base = Path(directory)
	project = base / 'project'
	project.mkdir()
	outside = base / 'outside'
	outside.mkdir()
	target = outside / 'input'
	(project / 'input').symlink_to(target)
	(project / 'Makefile.km').write_text('chosen : ./input\n\t$ cat $inputs[0] > copy\n')
	error = project / 'stderr'
	grants = [f'--allow-read={directory}', f'--allow-write={directory}', '--allow-run']
	with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
		process = subprocess.Popen([*runner, '-C', str(project), *grants, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
		try:
			wait_for(process, lambda: 'waiting for changes' in error.read_text(), error, 'external dangling link readiness')
			target.write_text('created')
			wait_for(process, lambda: read(project / 'copy') == 'created', error, 'external dangling target creation')
			target.write_text('updated')
			wait_for(process, lambda: read(project / 'copy') == 'updated', error, 'external symlink target update')
			failures = error.read_text().count('TGT_NO_RULE')
			target.unlink()
			wait_for(process, lambda: error.read_text().count('TGT_NO_RULE') > failures, error, 'external symlink target deletion')
			target.write_text('recreated')
			wait_for(process, lambda: read(project / 'copy') == 'recreated', error, 'external symlink target recreation')
			cases += 1
		finally:
			stop(process)

# Source files are deliberately read on each scan. Large source comments expose
# regular scans in /proc without fragile CPU or notification-latency thresholds.
if sys.platform == 'linux':
	for fallback in (False, True):
		with tempfile.TemporaryDirectory(prefix='kame-watch-notification-idle-') as directory:
			project = Path(directory)
			(project / 'input').write_text('initial')
			source = '# ' + 'x' * (16 * 1024) + '\n'
			if fallback:
				source += 'MARK = exists?[resource["mem://watch/missing"]]\n'
				source += 'chosen : ./input ; {shell = "sh"}\n\tprintf %s @{MARK} > exists; cat @{inputs[0]} > copy\n'
			else:
				source += 'chosen : ./input\n\t$ cat $inputs[0] > copy\n'
			(project / 'Makefile.km').write_text(source)
			error = project / 'stderr'
			grants = [f'--allow-read={directory}', '--allow-read=mem://watch/', f'--allow-write={directory}', '--allow-run'] if fallback else []
			with (project / 'stdout').open('w') as stdout, error.open('w') as stderr:
				process = subprocess.Popen([*runner, '-C', directory, *grants, '--watch', 'chosen'], stdout=stdout, stderr=stderr)
				try:
					wait_for(process, lambda: read(project / 'copy') == 'initial', error, 'idle watch readiness')
					time.sleep(1)
					io = Path(f'/proc/{process.pid}/io')
					before = int(io.read_text().split('rchar: ')[1].splitlines()[0])
					time.sleep(1)
					after = int(io.read_text().split('rchar: ')[1].splitlines()[0])
					if fallback:
						assert after - before >= len(source), 'unwatchable resource did not enable polling fallback'
					else:
						assert after - before < len(source), f'idle watch kept scanning: {after - before} bytes'
					(project / 'input').write_text('changed')
					wait_for(process, lambda: read(project / 'copy') == 'changed', error, 'idle wake or fallback update')
					if not fallback:
						fds = Path(f'/proc/{process.pid}/fd')
						before_fds = len(list(fds.iterdir()))
						for generation in range(6):
							reloaded = source.replace('cat $inputs[0] > copy', f'cat $inputs[0] > copy; $ printf {generation} > generation')
							(project / 'Makefile.km').write_text(reloaded)
							wait_for(process, lambda: read(project / 'generation') == str(generation), error, 'subscription refresh on source reload')
							time.sleep(.2)
						assert len(list(fds.iterdir())) <= before_fds + 4, 'source reload leaked notification descriptors'
					cases += 1
				finally:
					stop(process)

print(f'{cases} watch scenarios passed')

# EOF
