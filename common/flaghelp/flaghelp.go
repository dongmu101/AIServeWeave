// Package flaghelp groups standard Go flags by purpose in command help.
// Package flaghelp 在命令帮助中按用途展示标准 Go 参数。
package flaghelp

import (
	"flag"
	"fmt"
)

// Sections returns a function to call before registering each group of flags.
// Parsing and explicit-flag tracking stay on the original FlagSet.
// Sections 返回每组参数注册前调用的函数。解析和显式参数记录仍由原 FlagSet 负责。
func Sections(fs *flag.FlagSet) func(string) {
	var groups []*flag.FlagSet
	var current *flag.FlagSet
	title := "Other / 其他"
	seen := make(map[string]bool)
	// Use the standard formatter with the original defaults, even if an error
	// triggers help after a credential has already been supplied.
	// 即使解析失败前已传入凭据，帮助也只显示原始默认值。
	collect := func() {
		fs.VisitAll(func(f *flag.Flag) {
			if seen[f.Name] {
				return
			}
			if current == nil {
				current = flag.NewFlagSet(title, flag.ContinueOnError)
				groups = append(groups, current)
			}
			current.Var(f.Value, f.Name, f.Usage)
			current.Lookup(f.Name).DefValue = f.DefValue
			seen[f.Name] = true
		})
	}
	fs.Usage = func() {
		collect()
		out := fs.Output()
		fmt.Fprintf(out, "Usage of %s:\n", fs.Name())
		for _, group := range groups {
			fmt.Fprintf(out, "\n%s\n", group.Name())
			group.SetOutput(out)
			group.PrintDefaults()
		}
	}
	return func(next string) {
		collect()
		title, current = next, nil
	}
}
