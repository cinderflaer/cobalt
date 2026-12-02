package main

import (
	"fmt"
	"log"

	"github.com/cinderflaer/cobalt/internal/config"
)

func main() {
	cfg, err := config.Load("")
	if err != nil {
		log.Fatalf("cobalt: failed to load config: %v", err)
	}

	id := cfg.Firefox.ToIdentity()
	fmt.Printf("Cobalt bootstrap ready\n")
	fmt.Printf("  Home:      %s\n", cfg.UI.HomeURL)
	fmt.Printf("  Identity:  %s (%s)\n", id.UserAgent, id.TLSProfile)
	fmt.Printf("  Poisoning: enabled=%v (interval=%s, pool=%d)\n",
		cfg.Poisoning.Enabled, cfg.Poisoning.DecoyInterval, len(cfg.Poisoning.DecoyURLPools))
	fmt.Printf("  Mods:      enabled=%v (dirs=%v)\n", cfg.Mods.Enabled, cfg.Mods.Dirs)
}
