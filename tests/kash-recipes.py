"""Kash recipe and function ownership checks shared by native and WASM hosts."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

root, backend, binary = sys.argv[1:4]
part = sys.argv[4] if len(sys.argv) > 4 else 'all'
if part not in ('all', 'values', 'lifecycle'):
    raise SystemExit('expected all, values or lifecycle')
root = Path(root)
command = [binary] if backend == 'native' else ['node', os.environ.get('KAME_TEST_WASM_WRAPPER', str(root / 'dist/kame.js'))]
cases = 0
with tempfile.TemporaryDirectory() as temporary:
    project = Path(temporary)
    environment = dict(os.environ, MODE='ambient')
    def invoke(arguments, expected=None, code=None):
        global cases
        result = subprocess.run(command + arguments, cwd=project, env=environment,
                                text=True, capture_output=True, timeout=15)
        if code:
            assert result.returncode == 1 and code in result.stdout + result.stderr, (arguments, result)
        else:
            assert result.returncode == 0, (arguments, result)
            if expected is not None:
                assert result.stdout == expected, (arguments, result)
        cases += 1
        return result
    def recipe(text, args=None, expected=None, code=None):
        (project / 'Makefile.km').write_text(text)
        return invoke(args or ['chosen'], expected, code)
    def script(text, expected=None, code=None):
        return invoke(['do', 'run', '--allow-run', '--allow-read', '--allow-write', '-l', 'kash', '-c', text], expected, code)

    def check_deadline():
        recipe('chosen :\n\t$ sleep .08\n\t$ sleep .08\n', ['--timeout', '120', 'chosen'], code='RECIPE_TIMEOUT')
    if part == 'lifecycle':
        check_deadline()
        print(f'{backend}: {cases} Kash deadline cases passed')
        raise SystemExit(0)

    # Recipes use the direct Kash grammar by default.
    recipe('command[] =\n\t$ printf generated\nchosen :\n\tcommand[]\n', expected='generated')
    recipe('name = "build value"\nchosen :\n\t$ printf %s "$name"\n', expected='build value')
    recipe('chosen :\n\t$ printf %s $(printf captured)\n', expected='captured')
    recipe('chosen :\n\t$ printf %s $(printf value)\n\t$ printf %s $(printf value)\n', expected='valuevalue')
    recipe('chosen :\n\t$ printf first\n\t$ printf second | cat\n', expected='firstsecond')
    recipe('chosen :\n\t$ printf forbidden\n\tif true\n', code='PARSE_ERR')
    recipe('chosen :\n\t$ printf forbidden\n\tif true\n', ['--dry-run', 'chosen'], code='PARSE_ERR')
    assert not (project / 'forbidden').exists()

    # File rules prepare directories, wait for async commands, and verify outputs.
    recipe('./nested/result :\n\t$ printf artifact > $outputs[0]\n', ['./nested/result'])
    assert (project / 'nested/result').read_text() == 'artifact'
    recipe('./async-result :\n\t$ sh -c "sleep .03; printf async > async-result" &\n', ['./async-result'])
    assert (project / 'async-result').read_text() == 'async'
    if part == 'all':
        check_deadline()
    recipe('chosen :\n\t$ sh -c "if test -f retried; then printf success; else touch retried; exit 1; fi"\n', ['--retry', '1', 'chosen'], expected='success')

    (project / 'fresh-input').write_text('input')
    file_recipe = './fresh-output : ./fresh-input\n\t$ sh -c "printf x >> file-runs; printf result > fresh-output"\n'
    recipe(file_recipe, ['./fresh-output'])
    recipe(file_recipe, ['./fresh-output'])
    assert (project / 'file-runs').read_text() == 'x'
    recipe('SHELL = "/bin/sh"\n' + file_recipe.replace('$ ', ''), ['./fresh-output'])
    assert (project / 'file-runs').read_text() == 'xx'
    unbound = './unbound :\n\t$ sh -c "printf x >> unbound-runs; printf result > unbound"\n'
    recipe(unbound, ['./unbound'])
    recipe(unbound, ['./unbound'])
    assert (project / 'unbound-runs').read_text() == 'xx'

    # Environments inherit through prerequisites; shell overrides are local.
    recipe('chosen : child ; {env={MODE="parent"}}\n\t$ printenv MODE\nchild : ; {shell="/bin/sh"}\n\tprintf %s "$MODE"\n', expected='parentparent\n')
    recipe('chosen : child\n\t$ printf parent\nchild :\n\t$ printf child\n', expected='childparent')
    recipe('SHELL = $(touch forbidden)\nchosen :\n\t$ true\n', code='PHASE_INVALID')
    assert not (project / 'forbidden').exists()
    recipe('chosen : ; {env={MODE="rule"}}\n\t$ printenv MODE\n\t$ MODE=command printenv MODE\n', expected='rule\ncommand\n')

    # Declarations are inert, and calls retain their lexical scope and arguments.
    script('unused[] =\n\t$ touch forbidden\n$ printf constructed', expected='constructed')
    assert not (project / 'forbidden').exists()
    script('name := "lexical"\nshow[] =\n\t$ printf %s $name\nif true\n\tname := "caller"\n\tshow[]\n$ printf done', expected='lexicaldone')
    script('show[words...] =\n\t$ printf %s $join["-" words]\nshow["one" "two"]\n$ printf done', expected='one-twodone')
    script('show[] =\n\t$ printf x\n\t$ sleep .01\n\t$ printf y\nshow[]\nshow[]\n$ printf done', expected='xyxydone')
    script('show[] =\n\tvalue := 42\n\t$ printf %s $value\nshow[]\nshow[]\n$ printf done', expected='4242done')
    script('show[] =\n\t$ printf x &\n\t$ printf y\nshow[]\n$ printf done')
    script('stop[] =\n\t$ false\n\t$ touch forbidden\nstop[]', code='RECIPE_FAIL')
    script('bad[] =\n\t$ printf x\n\tif true', code='PARSE_ERR')
    assert not (project / 'forbidden').exists()
    script('value := 42\nvalue[]', code='EXPR_INVALID')
    script('show[] =\n\t$ printf %s $missing\nshow[]', code='REF_MISSING')
    script('show[] =\n\treturn "named"\nresult := $?(show[])\nout![result.value fmt[result.status]]', expected='named0')
    script('make[] =\n\tname := "retained"\n\tshow[] =\n\t\treturn name\n\treturn show\nshow := make[]\nresult := $?(show[])\nout![result.value fmt[result.status]]', expected='retained0')

    recipe('chosen :\n\t$ /usr/bin/printf permitted\n', expected='permitted')
    invoke(['do', 'run', '--allow-run=/usr/bin/printf', str(project / 'Makefile.km'), 'chosen'], expected='permitted')

    script('name := "outer"\nmake[] =\n\tunused := "temporary"\n\tshow[] =\n\t\treturn name\n\treturn show\nshow := make[]\nresult := $?(show[])\nout![result.value fmt[result.status]]', expected='outer0')

    # Rule stream attribution and caches cover the aggregate process output.
    text = 'cached chosen :\n\t$ printf first\n\t$ printf second\n\t$ sh -c "printf x >> executions"\n'
    recipe(text, expected='firstsecond')
    recipe(text, expected='firstsecond')
    assert (project / 'executions').read_text() == 'x'
    text = 'SHELL = "/bin/sh"\n' + text.replace('$ ', '')
    recipe(text, expected='firstsecond')
    assert (project / 'executions').read_text() == 'xx'
    result = recipe('chosen :\n\t$ sh -c "printf hello"\n', ['--json', 'chosen'])
    events = [json.loads(line) for line in result.stdout.splitlines()]
    streams = [event for event in events if event['type'] == 'stdout']
    assert ''.join(event['data'] for event in streams) == 'hello'
    assert all(event.get('target') == 'chosen' for event in streams), events
    started = [event for event in events if event['type'] == 'process-started']
    exited = [event for event in events if event['type'] == 'process-exited']
    assert len(started) == len(exited) == 1, events
    assert started[0]['request'] == exited[0]['request'], events
print(f'{backend}: {cases} Kash recipe and lexical function cases passed')
