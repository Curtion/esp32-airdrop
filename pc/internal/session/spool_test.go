package session

// HoldReceiveWorker takes the same disk slot an older transfer keeps until
// its outstanding OS operation finishes. The resumed job uses the real spool.
func HoldReceiveWorker(c *Controller) func() {
	c.receiveSlot <- struct{}{}
	return func() { <-c.receiveSlot }
}
