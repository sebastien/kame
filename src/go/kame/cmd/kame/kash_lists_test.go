package main

import (
	"bytes"
	"testing"
)

func TestKashPackedListConsumers(t *testing.T) {
	const code = `let xs = (split "," "a,b,c")
let saved = xs
echo (join ":" xs) (reduce str "" xs)
for x in xs
	echo $x
let mixed = (map (x => if (eq? x "b") then 7 else x) xs)
echo (json mixed)
set xs = (filter-out "b" xs)
echo (count xs) (json xs) (str saved.1) (json saved)
echo (count (filter "b!" (map (x => str x "!") (split "," "a,b,b"))))
let sizes = (map count (split "," "a,bb,ccc"))
let wide = (map (x => if (eq? x 3) then [x] else x) sizes)
echo (nth -1 sizes) (first sizes) (str sizes.1) (json sizes)
echo (json wide)
let fs = (map (x => (y => str x y)) saved)
echo (json (map (f => f "!") fs))
echo (json (map (x => (map (y => str x y) ["1","2"])) ["a","b"]))
`
	var out, errOut bytes.Buffer
	status := runNativeCLIIn(t, t.TempDir(), []string{"do", "run", "--lang", "kash", "-c", code}, nil, &out, &errOut)
	const want = `a:b:c abc
a
b
c
["a",7,"c"]
2 ["a","c"] b ["a","b","c"]
2
3 1 2 [1,2,3]
[1,2,[3]]
["a!","b!","c!"]
[["a1","a2"],["b1","b2"]]
`
	if status != 0 || out.String() != want {
		t.Fatalf("status=%d out=%q err=%q", status, out.String(), errOut.String())
	}
}
