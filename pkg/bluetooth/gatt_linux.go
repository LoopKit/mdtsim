package bluetooth

import (
	"bytes"
	"fmt"

	"github.com/paypal/gatt"
	"github.com/paypal/gatt/linux/cmd"
)

// ServerOptions is how a peripheral serves itself from adapter hci<n>, or
// from the first one with LE support when n is negative. With
// randomAddress it advertises from the random address set after the device
// is opened, rather than the adapter's own.
func ServerOptions(hci int, randomAddress bool) []gatt.Option {
	var ownAddressType uint8 // 0x00: public
	if randomAddress {
		ownAddressType = 0x01 // random
	}
	return []gatt.Option{
		gatt.LnxMaxConnections(1),
		gatt.LnxDeviceID(hci, true),
		gatt.LnxSetAdvertisingParameters(&cmd.LESetAdvertisingParameters{
			AdvertisingIntervalMin: 0x00f4,
			AdvertisingIntervalMax: 0x00f4,
			OwnAddressType:         ownAddressType,
			AdvertisingChannelMap:  0x7,
		}),
	}
}

// SetRandomAddress gives an opened device its own random static address.
// Opening the device resets the adapter, which clears any random address,
// and the advertising parameters only reach the adapter when it first
// advertises, so this goes after gatt.NewDevice and before the first
// advertisement.
func SetRandomAddress(d gatt.Device, address string) error {
	a, err := ParseStaticAddress(address)
	if err != nil {
		return err
	}
	var rsp bytes.Buffer
	if err := d.Option(gatt.LnxSendHCIRawCommand(cmd.LESetRandomAddress{RandomAddress: a}, &rsp)); err != nil {
		return fmt.Errorf("could not set the Bluetooth address to %s: %w", address, err)
	}
	if rsp.Len() == 0 || rsp.Bytes()[0] != 0x00 {
		return fmt.Errorf("the adapter refused Bluetooth address %s: response [% X]", address, rsp.Bytes())
	}
	return nil
}
