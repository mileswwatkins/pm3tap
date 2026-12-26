// Package watchdog keeps the PIC32 supervisor from rebooting the unit once
// the stock nx application (which normally feeds it) has been stopped.
package watchdog

import (
	"log"
	"time"

	"github.com/mileswwatkins/pm3tap/internal/ipp"
)

// Start feeds the watchdog on port every interval until the process exits.
func Start(port string, interval time.Duration) error {
	f, err := ipp.OpenSerial(port)
	if err != nil {
		return err
	}
	feed := func() {
		if _, err := f.Write([]byte("W")); err != nil {
			log.Printf("watchdog feed: %v", err)
		}
	}
	feed()
	go func() {
		for range time.Tick(interval) {
			feed()
		}
	}()
	return nil
}
