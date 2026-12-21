package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/cost"
)

type pricecardOptions struct {
	Source string
	Out    string
	Force  bool
}

func cmdPricecard(args []string, stdout, stderr io.Writer) int {
	usage := func() {
		fmt.Fprintln(stderr, `usage: tvt pricecard import --source dynatrace [flags]

Reads your negotiated Dynatrace Platform Subscription rate card from the
Account Management API and writes it as a tvt price card. Read-only: one
token request to Dynatrace SSO and one GET.

It needs an OAuth client an account admin creates in Account Management
(Identity and access management, OAuth clients) with the scopes
account-uac-read and account-env-read. Credentials come from the
environment: DT_ACCOUNT_UUID, DT_OAUTH_CLIENT_ID, DT_OAUTH_CLIENT_SECRET.
The access token is held in memory only. The card holds prices and the
rate card's dates, never the account, the client or a token.

Flags:`)
	}
	if len(args) == 0 || args[0] != "import" {
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
			usage()
			fmt.Fprintln(stderr, "  run 'tvt pricecard import -h' for the flags")
			return exitOK
		}
		usage()
		fmt.Fprintln(stderr, "  run 'tvt pricecard import -h' for the flags")
		return exitUsage
	}
	var o pricecardOptions
	fs := flag.NewFlagSet("pricecard import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { usage(); fs.PrintDefaults() }
	fs.StringVar(&o.Source, "source", "", "vendor to read the rate card from: dynatrace")
	fs.StringVar(&o.Out, "out", "dynatrace-rates.yaml", "price card to write")
	fs.BoolVar(&o.Force, "force", false, "replace the file if it exists")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return exitUsage
	}
	if o.Source != "dynatrace" {
		fmt.Fprintf(stderr, "tvt pricecard import: --source must be dynatrace, not %q\n", o.Source)
		return exitUsage
	}
	if o.Out == "" {
		fmt.Fprintln(stderr, "tvt pricecard import: --out must not be empty")
		return exitUsage
	}
	if err := runPricecardImport(context.Background(), o, os.Getenv, stdout); err != nil {
		fmt.Fprintf(stderr, "tvt pricecard import: %v\n", err)
		return exitError
	}
	return exitOK
}

// newDynatraceAccount builds the account reader; tests point it at a
// local server. pricecardNow is the clock that picks the card in force.
var (
	newDynatraceAccount = dynatrace.NewAccount
	pricecardNow        = time.Now
)

// importedCardName is the name of a card tvt pricecard import writes.
const importedCardName = "dynatrace-rate-card"

func runPricecardImport(ctx context.Context, o pricecardOptions, getenv func(string) string, out io.Writer) error {
	if !o.Force {
		if _, err := os.Lstat(o.Out); err == nil {
			return fmt.Errorf("%s exists: pass --force to replace it", o.Out)
		}
	}
	a, err := newDynatraceAccount(getenv("DT_ACCOUNT_UUID"), getenv("DT_OAUTH_CLIENT_ID"), getenv("DT_OAUTH_CLIENT_SECRET"))
	if err != nil {
		return fmt.Errorf("%w (set DT_ACCOUNT_UUID, DT_OAUTH_CLIENT_ID and DT_OAUTH_CLIENT_SECRET)", err)
	}
	cards, err := a.RateCards(ctx)
	if err != nil {
		return err
	}
	rc, err := dynatrace.CurrentRateCard(cards, pricecardNow().UTC())
	if err != nil {
		return err
	}
	b, err := rateCardYAML(rc)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(o.Out, b); err != nil {
		return err
	}
	priced := 0
	for _, c := range rc.Capabilities {
		if c.Price > 0 {
			priced++
		}
	}
	fmt.Fprintf(out, "Read the rate card in force %s to %s: %d capabilities, %d with a price, in %s.\n",
		rc.Start.Format("2006-01-02"), rc.End.Format("2006-01-02"), len(rc.Capabilities), priced, rc.Currency)
	fmt.Fprintf(out, "Wrote %s. Use it with `pricecard: %s` in tvt.yaml.\n", o.Out, o.Out)
	if p := priceOf(rc, cost.DynatraceMetricsIngest); p <= 0 {
		fmt.Fprintf(out, "It has no price for %s, so a scan cannot price metric keys with it.\n", cost.DynatraceMetricsIngest)
	}
	return nil
}

func priceOf(rc dynatrace.RateCard, key string) float64 {
	for _, c := range rc.Capabilities {
		if c.Key == key {
			return c.Price
		}
	}
	return 0
}

// rateCardYAML writes a rate card as a tvt price card: the price of one
// unit per capability, with the contract's own quote next to each as a
// comment. The result is parsed back before it is returned, so a card
// tvt would refuse is never written.
func rateCardYAML(rc dynatrace.RateCard) ([]byte, error) {
	period := rc.Start.Format("2006-01-02") + " to " + rc.End.Format("2006-01-02")
	var b strings.Builder
	b.WriteString("# Your Dynatrace Platform Subscription rate card, read from the Account\n")
	b.WriteString("# Management API by `tvt pricecard import --source dynatrace`.\n")
	b.WriteString("# In force " + period + ". Each price is for one unit of the capability.\n")
	b.WriteString("version: 1\n")
	b.WriteString("name: " + importedCardName + "\n")
	b.WriteString("currency: " + strconv.Quote(rc.Currency) + "\n")
	b.WriteString("source: " + strconv.Quote("Dynatrace Account Management API rate card, in force "+period) + "\n")
	b.WriteString("dynatrace:\n  capabilities:\n")
	for _, c := range rc.Capabilities {
		line := "    " + c.Key + ": " + strconv.FormatFloat(c.Price, 'f', -1, 64)
		if note := oneLine(strings.TrimSpace(c.Name + ": " + c.Quoted)); c.Quoted != "" {
			line += "  # " + note
		} else if c.Name != "" {
			line += "  # " + oneLine(c.Name)
		}
		b.WriteString(line + "\n")
	}
	out := []byte(b.String())
	card, err := cost.Parse(out)
	if err != nil {
		return nil, fmt.Errorf("the rate card does not make a price card tvt reads: %w", err)
	}
	if card.Dynatrace == nil || len(card.Dynatrace.Capabilities) != len(rc.Capabilities) {
		return nil, errors.New("the rate card lost capabilities when written as a price card")
	}
	return out, nil
}

// oneLine keeps a comment on its line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
