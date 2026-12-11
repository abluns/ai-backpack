package tests

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// TestSingleInstanceNameIsFixed 锁定单实例身份不随 exe 文件名漂移。
// MyGo 默认用可执行文件名做锁标识，改名后的副本会被当成另一个软件同时运行；
// 而所有副本共用同一个数据目录，并跑会互相覆盖配置，因此 SetName 必须在取锁前调用，
// 且参数是固定值而不是 App.Name()。启动两个真实进程才能验证转发行为，
// 这里用 AST 守住启动契约，避免注释或字符串里的同名文本造成误报。
func TestSingleInstanceNameIsFixed(t *testing.T) {
	src := readRepoSrc(t, "main.go")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	setName, lock := token.NoPos, token.NoPos
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "SetName":
			if !setName.IsValid() {
				setName = call.Pos()
			}
			if len(call.Args) != 1 {
				t.Errorf("SetName 需要且只能有一个参数")
			} else if _, dynamic := call.Args[0].(*ast.CallExpr); dynamic {
				t.Errorf("SetName 参数不能是运行时计算的调用（如 App.Name），否则锁标识仍随 exe 文件名变化")
			}
		case "RequestSingleInstanceLock":
			if !lock.IsValid() {
				lock = call.Pos()
			}
		}
		return true
	})

	if !setName.IsValid() {
		t.Fatal("main.go 未把单实例身份固定为 config.AppName")
	}
	if !lock.IsValid() {
		t.Fatal("main.go 未调用 RequestSingleInstanceLock")
	}
	if setName > lock {
		t.Fatal("SetName 必须在 RequestSingleInstanceLock 之前调用，否则锁仍按 exe 文件名区分")
	}
}
