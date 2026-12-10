package podman

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// Exec runs cmd in a running container and returns what it wrote to stdout
// and stderr, and its exit code.
func (c *Client) Exec(ctx context.Context, container string, cmd []string) (stdout, stderr []byte, code int, err error) {
	res, err := c.call(ctx, c.long(), http.MethodPost, "/containers/"+url.PathEscape(container)+"/exec",
		map[string]any{"AttachStdout": true, "AttachStderr": true, "Cmd": cmd})
	if err != nil {
		return nil, nil, 0, err
	}
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return nil, nil, 0, apiError(res)
	}
	var created struct{ Id string }
	err = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	if err != nil || created.Id == "" {
		return nil, nil, 0, fmt.Errorf("podman exec: no session id (%v)", err)
	}

	res, err = c.call(ctx, c.long(), http.MethodPost, "/exec/"+created.Id+"/start", map[string]any{"Detach": false, "Tty": false})
	if err != nil {
		return nil, nil, 0, err
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return nil, nil, 0, apiError(res)
	}
	var out, errOut bytes.Buffer
	err = demux(res.Body, &out, &errOut)
	res.Body.Close()
	if err != nil {
		return out.Bytes(), errOut.Bytes(), 0, fmt.Errorf("podman exec output: %w", err)
	}

	res, err = c.call(ctx, c.long(), http.MethodGet, "/exec/"+created.Id+"/json", nil)
	if err != nil {
		return out.Bytes(), errOut.Bytes(), 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return out.Bytes(), errOut.Bytes(), 0, apiError(res)
	}
	var info struct{ ExitCode int }
	if err := json.NewDecoder(res.Body).Decode(&info); err != nil {
		return out.Bytes(), errOut.Bytes(), 0, err
	}
	return out.Bytes(), errOut.Bytes(), info.ExitCode, nil
}

// demux splits Docker's multiplexed stream (frames of an 8-byte header: the
// stream, three zeros and a big-endian length) into stdout and stderr.
func demux(r io.Reader, stdout, stderr io.Writer) error {
	var h [8]byte
	for {
		if _, err := io.ReadFull(r, h[:]); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		w := stdout
		if h[0] == 2 {
			w = stderr
		}
		if _, err := io.CopyN(w, r, int64(binary.BigEndian.Uint32(h[4:]))); err != nil {
			return err
		}
	}
}
