package eval

import (
	"kame/core"
	"kame/internal/mem"
)

func (p *Program) newOperationCallable(name string) core.Value {
	for i := range p.OperationFunctions {
		f := p.OperationFunctions[i]
		if f.OperationName == name {
			return core.Value{Kind: core.Callable, Callable: f, CallableMetadata: &f.CallableMetadata, Text: f.OperationName}
		}
	}
	f := mem.Alloc[Function](p.Alloc)
	f.Kind, f.Owner, f.OperationName = FunctionOperation, p, name
	operation := p.Registry.lookup(name)
	if operation != nil && operation.MinArity == operation.MaxArity {
		f.Arity = operation.MinArity
	}
	p.OperationFunctions = append(p.OperationFunctions, f)
	return core.Value{Kind: core.Callable, Callable: f, CallableMetadata: &f.CallableMetadata, Text: f.OperationName}
}

func (p *Program) operationForCallable(f *Function) *Operation {
	if f.Owner != p {
		return nil
	}
	return p.Registry.lookup(f.OperationName)
}
