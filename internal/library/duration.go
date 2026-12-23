package library

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var errInvalidDuration = errors.New("ffprobe returned an invalid duration")

// unreadableAudio reports whether a probeDuration error means that ffprobe ran
// normally but could not read the file, rather than being missing or stopped.
func unreadableAudio(err error) bool {
	var exit *exec.ExitError
	return errors.Is(err, errInvalidDuration) || (errors.As(err, &exit) && exit.Exited())
}

func probeDuration(ctx context.Context, ffprobe string, file *os.File) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-protocol_whitelist", "fd",
		"-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", "-fd", "0", "-i", "fd:")
	cmd.Stdin = file
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("run ffprobe: %w", err)
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 || seconds > 2147483647 {
		return 0, errInvalidDuration
	}
	rounded := int(math.Round(seconds))
	if rounded == 0 {
		rounded = 1
	}
	return rounded, nil
}
