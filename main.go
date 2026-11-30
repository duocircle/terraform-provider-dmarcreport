package main

import (
	"context"
	"flag"
	"log"

	"github.com/duocircle/terraform-provider-dmarcreport/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
)

// version is set by GoReleaser at build time.
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers like delve")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/duocircle/dmarcreport",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err.Error())
	}
}
