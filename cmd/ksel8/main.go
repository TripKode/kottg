// Command ksel8 prints KSEL-8 selectors or KVI identities for local contract gates.
package main

import (
	"fmt"
	"os"
	"strings"

	"tc_node_validator_v2/security"
)

func main() {
	if len(os.Args) < 2 {
		return
	}
	value := os.Args[1]
	if strings.Contains(value, "(") && strings.HasSuffix(value, ")") {
		fmt.Printf("%s %s\n", value, security.GenerateKSEL8Hex(value))
		return
	}
	fmt.Printf("%s %s\n", value, security.GenerateIdentityHex(value))
}
