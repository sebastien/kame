/* Standalone public ABI check; no reactor build needed.
 * cc -std=c11 -Wall -Wextra -Werror -fsyntax-only tests/wasm/test-wasm-header.c
 */
#include "../../src/c/wasm/kame_wasm.h"

_Static_assert(KAME_WASM_OK == 0, "OK status");
_Static_assert(KAME_WASM_HANDLE_INVALID == 1, "invalid-handle status");
_Static_assert(KAME_WASM_NO_MEMORY == 2, "out-of-memory status");
_Static_assert(KAME_WASM_BUFFER_TOO_SMALL == 3, "short-buffer status");
_Static_assert(KAME_WASM_STATE_INVALID == 4, "invalid-state status");
_Static_assert(KAME_WASM_DIAGNOSTIC == 5, "diagnostic status");
_Static_assert(KAME_WASM_HOST_NEEDED == 6, "host-needed status");
_Static_assert(KAME_WASM_REQUEST_EXPAND_GLOB == 6, "glob request");
_Static_assert(KAME_WASM_REQUEST_COMMAND_GLOB == 48, "command glob request");
_Static_assert(KAME_WASM_REQUEST_PLUGIN == 26, "existing request boundary");
_Static_assert(KAME_WASM_REQUEST_FILE_CONTENT == 27, "file-content request");
_Static_assert(KAME_WASM_REQUEST_TOOL_CONTENT == 28, "tool-content request");
_Static_assert(KAME_WASM_REQUEST_OUTPUT_CONTENT == 29, "output-content request");
_Static_assert(KAME_WASM_REQUEST_LSTAT == 30, "lstat request");
_Static_assert(KAME_WASM_REQUEST_READLINK == 31, "readlink request");
_Static_assert(KAME_WASM_REQUEST_PUBLISH_FILE == 39, "no-clobber publication request");
_Static_assert(KAME_WASM_REQUEST_PROCESS_ORDER == 36, "ordered process graph");
_Static_assert(KAME_WASM_REQUEST_PROCESS_FAILURE_POLICY == 37, "process graph failure collection");
_Static_assert(KAME_WASM_REQUEST_PROCESS_EACH == 38, "per-record process");
_Static_assert(KAME_WASM_REQUEST_LOAD_SOURCE == 42, "source loading");
_Static_assert(KAME_WASM_REQUEST_DIRECTORY_CHECK == 43, "directory probe");
_Static_assert(KAME_WASM_REQUEST_PROCESS_SIGNAL == 44, "process signal");
_Static_assert(KAME_WASM_REQUEST_DECLARATION_FILES == 45, "declaration discovery");
