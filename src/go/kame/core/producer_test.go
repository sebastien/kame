package core

import "testing"

func TestForgetDependencyUsesCanonicalKey(t *testing.T) {
	for _, spelling := range []string{"./input.txt", "input.txt"} {
		t.Run(spelling, func(t *testing.T) {
			e := NewEngine(nil)
			defer e.Free()
			key := ResourceKey{Kind: ResourceFile, Name: "./input.txt"}
			input := e.Add(key, nil, nil)
			e.Publish(input, NewString(nil, "sample"))
			node := e.Add(ResourceKey{Kind: ResourceTarget, Name: "consumer"}, func(c *EngineContext, _ int64) ProducerResult {
				if !c.Dependency(key) || !c.HasDependency(key) {
					t.Fatal("file dependency not current")
				}
				c.ForgetDependency(ResourceKey{Kind: ResourceFile, Name: spelling})
				if c.HasDependency(key) || len(input.Dependents) != 0 {
					t.Fatalf("forgetting %q left a forward or reverse edge", spelling)
				}
				return ProducerCompleted
			}, nil)
			root := e.RequestRoot(node)
			defer e.Release(root)
			if e.Step() != node {
				t.Fatal("consumer did not run")
			}
		})
	}
}
