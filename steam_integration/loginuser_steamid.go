package steam_integration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/arelate/southern_light/steam_vdf"
)

// 0x0110000100000000
const baseId = 76561197960265728

func SteamIdFromUserId(userIdStr string) (int64, error) {

	userId, err := strconv.ParseInt(userIdStr, 10, 64)
	if err != nil {
		return -1, err
	}

	return userId - baseId, nil
}

// GetSteamAccountNameId reads the Steam account identity of the game's owner
// from loginusers.vdf: the account name (SteamAppUser) and the numeric
// Steam ID (SteamUser).
func GetSteamAccountNameId(absSteamRoot string) (accountName, steamId string, err error) {

	absLoginUsersPath := filepath.Join(absSteamRoot, "config", "loginusers.vdf")

	loginUsersFile, err := os.Open(absLoginUsersPath)
	if err != nil {
		return "", "", fmt.Errorf("cannot read loginusers.vdf at %s: %w", absLoginUsersPath, err)
	}
	defer loginUsersFile.Close()

	kvLoginUsers, err := steam_vdf.ReadText(loginUsersFile)
	if err != nil {
		return "", "", err
	}

	users, err := kvLoginUsers.At("users")
	if err != nil {
		return "", "", err
	}

	for _, user := range users.Values {
		if accountName, ok := user.Values.Val("AccountName"); ok && accountName != "" {
			if steamIdStr, err := SteamIdFromUserId(user.Key); err == nil {
				steamId = strconv.FormatInt(steamIdStr, 10)
			}
			return accountName, steamId, nil
		}
	}

	return "", "", errors.New("no AccountName found in " + absLoginUsersPath)
}
