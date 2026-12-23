package firmware

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/feedback"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// The owner's actions on a Dot 4 whose 6.18 slots are images (INSTALLER-618 10.3a, 10.7): finishing or
// canceling an update that stopped half way, and the explicit consent of a low-space migration update. They
// are buttons and a text sensor beside the other update tools, on that unit only. Pressing one is the owner's
// explicit action; nothing here is ever pressed by the daemon.

type imageEntities struct {
	resume, cancel               *esphome.Button
	consentInstaller, consentUSB *esphome.Button
	notice                       *esphome.TextSensor
}

func imageButton(id, name, icon string, press func()) *esphome.Button {
	return &esphome.Button{
		Base:    esphome.Base{ObjectID: id, Name: name, Icon: icon, Category: esphome.CategoryDiagnostic},
		OnPress: press,
	}
}

func (u *Firmware) buildImage() {
	i := &imageEntities{}
	i.resume = imageButton("update_resume", "Finish update and restart", "mdi:restart", func() { safe.Go("update resume", u.ImageResume) })
	i.cancel = imageButton("update_cancel", "Cancel pending update", "mdi:cancel", func() { safe.Go("update cancel", u.ImageCancel) })
	i.consentInstaller = imageButton("update_consent_installer_only", update.ButtonInstallerOnly, "mdi:check-bold",
		func() { safe.Go("update consent", func() { u.Consent(update.ModeInstallerOnly) }) })
	i.consentUSB = imageButton("update_consent_usb_only", update.ButtonUSBOnly, "mdi:check-bold",
		func() { safe.Go("update consent", func() { u.Consent(update.ModeUSBOnly) }) })
	i.notice = &esphome.TextSensor{
		Base: esphome.Base{ObjectID: "update_notice", Name: "Update notice", Icon: "mdi:information-outline", Category: esphome.CategoryDiagnostic},
	}
	i.notice.Set("")
	u.image = i
}

// imageEntityList is what a unit with image slots adds to the update tools; nothing on any other unit.
func (u *Firmware) imageEntityList() []esphome.Entity {
	if !update.ImageMode() || u.image == nil {
		return nil
	}
	i := u.image
	return []esphome.Entity{i.resume, i.cancel, i.consentInstaller, i.consentUSB, i.notice}
}

// setNotice puts the text of the update card (a consent card, the D1 sentence, a refusal) with the opt-in
// space report on the notice sensor in Home Assistant. The device's own pages don't show it.
func (u *Firmware) setNotice(text string) {
	_, report := update.MigrationNotice()
	if report != "" && text != "" {
		text += " " + report
	}
	if u.image != nil {
		u.image.notice.Set(component.Fit(text))
	}
}

// ImageResume is the owner's choice to finish a pending update and restart into it.
func (u *Firmware) ImageResume() {
	u.imageChoice("resume", update.ImageResume(context.Background(), nil))
}

// ImageCancel is the owner's choice to cancel a pending update.
func (u *Firmware) ImageCancel() {
	u.imageChoice("cancel", update.ImageCancel(context.Background()))
}

func (u *Firmware) imageChoice(verb string, err error) {
	switch {
	case err == nil:
		u.setNotice("")
	case errors.Is(err, update.ErrInstalling):
		u.setNotice("An update is already running.")
	default:
		slog.Error("update choice refused", "verb", verb, "err", err)
		u.Settled(EventFailed, verb+" refused: "+strings.TrimPrefix(err.Error(), "update: "))
		feedback.Failure()
	}
}

// Consent is the owner's explicit consent to the low-space migration update the card offered. The mode is the
// button's; the card's id is the measurement the owner was shown. The update then runs again, and under the
// update lock echod re-measures and uses the consent only if it still gives that card.
func (u *Firmware) Consent(mode string) {
	offer, ok := update.CurrentMigrationOffer()
	if !ok || offer.Mode != mode {
		u.setNotice(strings.TrimPrefix(update.ErrNoOffer.Error(), "update: "))
		return
	}
	if err := update.GrantMigrationConsent(offer.Mode, offer.ID); err != nil {
		u.setNotice(strings.TrimPrefix(err.Error(), "update: "))
		return
	}
	u.Install(context.Background())
}

// consentNeeded handles an update that stopped for the owner's consent: it is not a failure, so the card
// shows the offer and nothing else (no failure event, no failure pattern on the ring).
func (u *Firmware) consentNeeded(found update.Manifest, err error) bool {
	var need *update.ConsentNeededError
	if !errors.As(err, &need) {
		return false
	}
	u.mu.Lock()
	u.failed = need.Offer.Text
	u.phase, u.target = "consent", found.Version
	listener := u.progressListener
	u.mu.Unlock()
	if listener != nil {
		listener(false, 0, "consent", found.Version, need.Offer.Text)
	}
	u.publish(found)
	u.setNotice(strings.TrimPrefix(err.Error(), "update: "))
	return true
}
