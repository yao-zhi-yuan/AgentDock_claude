// Command buggy-go-service is a tiny example service used as the target for
// AgentDock Verify's coding-agent runs. It intentionally ships with:
//   - a functional bug (service.NormalizeName is a no-op; its unit test fails);
//   - an architecture violation (handler imports repository directly instead of
//     going through the service layer).
//
// It is a self-contained module (its own go.mod) so a sandbox can build/test it
// in isolation without touching the parent runtime module.
package main

import (
	"fmt"

	"github.com/agentdock/agentdock-verify/examples/buggy-go-service/internal/handler"
	"github.com/agentdock/agentdock-verify/examples/buggy-go-service/internal/repository"
)

func main() {
	repo := repository.New()
	h := handler.New(repo)
	msg, err := h.Greet(1)
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println(msg)
}
