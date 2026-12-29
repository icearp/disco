package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/plugin"
)

// policy returns the command that prints what a scan must be allowed. The documents are
// printed as the plugin wrote them, because their form is the provider's.
func (p *program) policy() *cobra.Command {
	return &cobra.Command{
		Use: "policy <key>", Short: "Print the read-only policies that a scan needs",
		Long: "Print the read-only policies that a scan of everything the plugin can collect needs.\n\n" +
			"The key names the plugin, such as aws. The policies are printed one after another, with an empty line between two.",
		RunE: func(command *cobra.Command, args []string) error {
			if err := p.globals.settle(command.InheritedFlags()); err != nil {
				return err
			}
			key, err := oneKey(command, args)
			if err != nil {
				return err
			}
			if err = p.globals.checkOutput(asTable, asJSON); err != nil {
				return err
			}
			return p.withPlugin(command.Context(), key, func(running *app.Plugin, _ app.Redactor, _ []plugin.Option) error {
				return p.printPolicies(key, running.Provider.Descriptor().Policies)
			})
		},
	}
}

func (p *program) printPolicies(key string, policies []string) error {
	if len(policies) == 0 {
		return fmt.Errorf("the plugin %s does not say what a scan must be allowed; look in the plugin's own documentation", key)
	}
	if _, err := fmt.Fprintln(p.stdout, strings.Join(policies, "\n\n")); err != nil {
		return fmt.Errorf("print the policies: %w", err)
	}
	p.say("Policies: %d. A scan needs all of them.", len(policies))
	return nil
}
