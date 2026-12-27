package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// joinBoard adds a machine that starts from an SD card (a Raspberry Pi):
// nothing to reach over SSH yet. The server builds its card image (ARM,
// under QEMU), the machine's host key goes into the image, and the person
// writes it to a card and boots the machine, which joins the tailnet and
// reports.
func (j joiner) joinBoard(whoName string) error {
	board := j.flags["board"]
	p, err := onboard.BoardProbe(board)
	if err != nil {
		return err
	}
	j.ui.header("vex join "+board, [][2]string{
		{"Fleet", sBold.Render(j.serverName()) + sDim.Render(" · ") + whoName + "  " + sPill.Render(" admin ")},
		{"Machine", p.OS + sDim.Render(" · ") + "an SD card image, written by you"},
	}, p)

	name, err := j.ask.ask("name", "Name it", j.flags["name"])
	if err != nil {
		return err
	}
	if err := onboard.CheckName(name); err != nil {
		return err
	}
	req := hub.MachineRequest{Name: name, Probe: p, Replace: has(j.flags, "replace"), PlainKey: j.local != ""}
	if !req.Replace && j.ask.term != nil && j.inFleet(name) {
		return fmt.Errorf("%s is already in the fleet (--replace takes its place)", name)
	}
	user, err := j.ask.ask("user", "Who uses it (a user name, or none)", j.flags["user"])
	if err != nil {
		return err
	}
	if user != "none" && user != "" {
		req.Users = []string{user}
	}
	kind, err := j.ask.choose("kind", "What is it", kindOptions, flagOr(j.flags, "kind", "server"))
	if err != nil {
		return err
	}
	req.Modules = []byte(kinds[kind])

	j.ui.plan([2]string{"add", "Add to fleet"}, [2]string{"image", "Build its SD card image"},
		[2]string{"ready", "Write it to an SD card"}, [2]string{"report", "Wait for it to boot and report"})
	resp, hostKey, err := j.requestMachine(req)
	if err != nil {
		return err
	}

	tmp, err := os.MkdirTemp("", "vex-join-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	repo := filepath.Join(tmp, "fleet")
	from := resp.Repo
	if j.repoDir != "" {
		from = j.repoDir
	}
	if _, err := j.run.Run(nil, "git", "clone", "--quiet", from, repo); err != nil {
		return fmt.Errorf("cloning the fleet repo: %v", err)
	}
	result := filepath.Join(tmp, "result")
	j.ui.retitle("image", "Build its SD card image (ARM: slow the first time)")
	if err := j.run.Stream("nix", "build", "-L", "--out-link", result,
		"path:"+repo+"#nixosConfigurations."+name+".config.system.build.sdImage"); err != nil {
		return fmt.Errorf("building the image failed: %v (%s is in the fleet repo; fix and run vex join --board=%s --replace)", err, name, board)
	}
	built, _ := filepath.Glob(filepath.Join(result, "sd-image", "*.img"))
	if len(built) != 1 {
		return errors.New("the build made no SD card image")
	}
	dir := flagOr(j.flags, "image-dir", ".")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	img := filepath.Join(dir, name+".img")
	if err := copyFile(built[0], img, 0o600); err != nil {
		return err
	}
	write := j.writeKey
	if write == nil {
		write = onboard.WriteHostKey
	}
	if err := write(img, hostKey, resp.HostKeyPub); err != nil {
		os.Remove(img)
		return err
	}
	if _, err := j.run.Run(nil, "zstd", "-q", "-T0", "--rm", "-f", img, "-o", img+".zst"); err != nil {
		os.Remove(img)
		return fmt.Errorf("compressing the image: %v", err)
	}
	img += ".zst"
	_ = os.Chmod(img, 0o640)
	size := ""
	if st, err := os.Stat(img); err == nil {
		size = fmt.Sprintf("%.1f GB", float64(st.Size())/1e9)
	}
	j.ui.done("image", "SD card image built", size)

	get := img
	if j.local != "" {
		get = "ssh " + j.server + " image " + name + " > " + name + ".img.zst"
	}
	j.ui.done("ready", "Write it to an SD card", get)
	fmt.Fprint(j.out, "\n"+box("Write "+name+"'s image to an SD card", []string{"",
		sDim.Render("get it     ") + get,
		sDim.Render("write it   ") + "zstd -dc " + name + ".img.zst | sudo dd of=/dev/sdX bs=4M conv=fsync status=progress",
		sDim.Render("           ") + "(or Raspberry Pi Imager: Use custom)",
		sDim.Render("boot it    ") + "card in, Ethernet in, power on: it joins the tailnet and reports",
		"",
		sDim.Render("The image holds " + name + "'s host key: keep it to yourself."), ""}, cAmber))
	j.waitForReport(name, resp.Rev, "root@"+name, "has its image")
	if j.local != "" {
		// It runs: the server need not keep its key in an image.
		_ = os.Remove(img)
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, mode)
}
