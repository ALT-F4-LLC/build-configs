// Command python-cacert updates the python-service CA pin from Vorpal's main
// branch. Run it from the repository root.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ALT-F4-LLC/build-configs/internal/pythoncacert"
)

func main() {
	dryRun := flag.Bool("dry-run", false, "verify and list changes without writing them")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	result, err := pythoncacert.Update(ctx, ".", fetch, *dryRun)
	if err != nil {
		log.Print(err)
		cancel()
		os.Exit(1) //nolint:gocritic // cancel already ran
	}
	fmt.Printf("Vorpal %s pins curl-cacert %s; python-cacert was %s\n", result.Commit, result.To, result.From)
	verb := "updated"
	if *dryRun {
		verb = "would update"
	}
	for _, file := range result.Files {
		fmt.Println(verb, file)
	}
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(url, "https://api.github.com/") {
		request.Header.Set("Accept", "application/vnd.github.sha")
		if token := os.Getenv("GITHUB_TOKEN"); token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, response.Status)
	}
	return io.ReadAll(io.LimitReader(response.Body, 16<<20))
}
