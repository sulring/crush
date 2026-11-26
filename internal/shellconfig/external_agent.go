package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
)

// handleExternalAgent implements the `external_agent` builtin.
//
// Usage:
//
//	external_agent add <name> [--command CMD] [--args ARG ...]
//	    [--prompt-via arg|stdin] [--read-args ARG ...] [--write-args ARG ...]
//	    [--env KEY VALUE ...] [--description TEXT] [--timeout SECONDS]
//	    [--disabled true|false]
//	external_agent remove <name>   (alias: rm)
//
// "add" defines or updates an external agent CLI; a bare
// `external_agent add claude` enables the built-in claude preset. Repeated
// calls with the same <name> update the same entry. "remove" deletes it.
func handleExternalAgent(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: external_agent add <name> [flags] | external_agent remove <name>")
	}

	switch args[1] {
	case "add":
		return externalAgentAdd(b, args, stderr)
	case "remove", "rm":
		return externalAgentRemove(b, args, stderr)
	default:
		return usage(stderr, fmt.Sprintf("external_agent: unknown subcommand %q (expected add or remove)", args[1]))
	}
}

// externalAgentAddFlags is the declarative flag surface for
// `external_agent add`. Values are used literally, so none are templates.
var externalAgentAddFlags = []flagSpec{
	{name: "--command", jsonKey: "command", kind: flagString, op: opSet},
	{name: "--args", jsonKey: "args", kind: flagString, op: opAppend},
	{name: "--prompt-via", jsonKey: "prompt_via", kind: flagString, op: opSet, validate: func(v any) error {
		switch v.(string) {
		case "arg", "stdin":
			return nil
		}
		return fmt.Errorf("--prompt-via must be arg or stdin, got %q", v)
	}},
	{name: "--read-args", jsonKey: "read_args", kind: flagString, op: opAppend},
	{name: "--write-args", jsonKey: "write_args", kind: flagString, op: opAppend},
	{name: "--env", child: "env", kind: flagKeyValue, op: opSetChild},
	{name: "--description", jsonKey: "description", kind: flagString, op: opSet},
	{name: "--timeout", jsonKey: "timeout", kind: flagInt, op: opSet},
	{name: "--disabled", jsonKey: "disabled", kind: flagBool, op: opSet},
}

func externalAgentAdd(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: external_agent add <name> [--command CMD] [--args ARG ...] [--prompt-via arg|stdin] [--read-args ARG ...] [--write-args ARG ...] [--env KEY VALUE ...] [--description TEXT] [--timeout SECONDS] [--disabled true|false]")
	}
	name := args[2]
	a := childMap(b.section("external_agents"), name)
	if err := applyFlags(externalAgentAddFlags, args, 3, a, "external_agent add", stderr); err != nil {
		return err
	}
	slog.Debug("External agent recorded", "name", name)
	return nil
}

func externalAgentRemove(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: external_agent remove <name>")
	}
	delete(b.section("external_agents"), args[2])
	return nil
}
