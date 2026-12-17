package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
)

type declaration struct {
	Text string `json:"text"`
	Link string `json:"link,omitempty"`
}

// The boxes of the ePost form that --accept-declarations ticks, with the documents they refer to.
var declarations = []declaration{
	{Text: "I confirm the correctness of the information I have entered in the item shipment."},
	{Text: "I have read the Dangerous and Prohibited Goods Leaflet, and the shipment contains none of these goods.",
		Link: "https://epost.cypruspost.gov.cy/Content/DangerousProhibitedGoods/upuFlyer2021En.pdf"},
	{Text: "I have read and accept the Terms and Conditions of the service I will use.",
		Link: "https://epost.cypruspost.gov.cy/Content/TermsOfServicePdf/terms-en.pdf"},
}

// declare asks for each declaration in turn and stops at the first answer that is not yes.
func declare(ctx context.Context, in io.Reader, out io.Writer) bool {
	lines := make(chan string)
	go func() {
		// Reading cannot be interrupted, so it runs aside: Ctrl+C still ends the run.
		r := bufio.NewReader(in)
		for {
			l, err := r.ReadString('\n')
			if err != nil && l == "" {
				close(lines)
				return
			}
			select {
			case lines <- l:
			case <-ctx.Done():
				return
			}
		}
	}()
	fmt.Fprintln(out, "cypost will tick these boxes of the ePost form in your name. You make these declarations to Cyprus Post yourself.")
	for i, d := range declarations {
		fmt.Fprintf(out, "\n%d. %s\n", i+1, d.Text)
		if d.Link != "" {
			fmt.Fprintf(out, "   %s\n", d.Link)
		}
		fmt.Fprint(out, "   Do you accept? [y/N] ")
		select {
		case <-ctx.Done():
			fmt.Fprintln(out)
			return false
		case a, ok := <-lines:
			if a = strings.ToLower(strings.TrimSpace(a)); !ok || a != "y" && a != "yes" {
				return false
			}
		}
	}
	fmt.Fprintln(out, "\nTo skip these questions next time, pass --accept-declarations.")
	return true
}
