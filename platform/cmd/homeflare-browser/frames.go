package main

import "io"

// closeWatcher passes a client's WebSocket bytes on and calls onClose when
// a Close frame goes by: a client that disconnects (Puppeteer's
// disconnect()) can leave the TCP connection open, and the session must be
// free to join again. It reads only frame headers; payloads pass untouched.
type closeWatcher struct {
	w       io.Writer
	onClose func()

	hdr  []byte // the frame header read so far
	skip uint64 // payload bytes left in the current frame
}

func (c *closeWatcher) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.scan(p[:n])
	return n, err
}

func (c *closeWatcher) scan(p []byte) {
	for len(p) > 0 {
		if c.skip > 0 {
			k := min(uint64(len(p)), c.skip)
			c.skip -= k
			p = p[k:]
			continue
		}
		c.hdr = append(c.hdr, p[0])
		p = p[1:]
		if len(c.hdr) < 2 {
			continue
		}
		need := 2
		switch c.hdr[1] & 0x7f {
		case 126:
			need += 2
		case 127:
			need += 8
		}
		if c.hdr[1]&0x80 != 0 {
			need += 4 // mask
		}
		if len(c.hdr) < need {
			continue
		}
		length := uint64(c.hdr[1] & 0x7f)
		switch length {
		case 126:
			length = uint64(c.hdr[2])<<8 | uint64(c.hdr[3])
		case 127:
			length = 0
			for _, b := range c.hdr[2:10] {
				length = length<<8 | uint64(b)
			}
		}
		if c.hdr[0]&0x0f == 0x8 && c.onClose != nil {
			c.onClose()
		}
		c.skip, c.hdr = length, c.hdr[:0]
	}
}
