package main

import (
	"context"
	"log"
	"time"
)

const maxStartupDelay = 5 * time.Second

// waitFor repete check até uma dependência responder, com intervalos
// crescentes. Assim o motor pode ser iniciado antes dela, ou reiniciado
// enquanto ela ainda está fora, e continuar de onde parou.
func waitFor(ctx context.Context, name string, check func(context.Context) error) error {
	delay := 500 * time.Millisecond
	for attempt := 1; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := check(attemptCtx)
		cancel()
		if err == nil {
			if attempt > 1 {
				log.Printf("%s disponível após %d tentativas", name, attempt)
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("%s indisponível; nova tentativa em %s: %v", name, delay, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, maxStartupDelay)
	}
}
