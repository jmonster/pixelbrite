use anyhow::{Context, Result, ensure};
use data_encoding::BASE64URL_NOPAD;
use iroh::{SecretKey, Signature};
use serde::{Deserialize, Serialize};

use crate::wire::{HostInfo, MESSAGE_LIMIT};

const DOMAIN: &[u8] = b"pixelbrite/link/invitation/1\0";

#[derive(Serialize, Deserialize)]
pub struct Invitation {
    pub info: HostInfo,
    pub secret: [u8; 32],
    pub by_pass: bool,
}

impl Invitation {
    // The host ID in a saved link authenticates later changes to its relay list.
    // Keep the original postcard fields first for readers that only use invitations to join.
    pub fn to_text(&self, key: &SecretKey) -> Result<String> {
        let mut bytes = postcard::to_stdvec(self)?;
        let signature = key.sign(&[DOMAIN, &bytes].concat());
        bytes.extend(signature.to_bytes());
        ensure!(bytes.len() <= MESSAGE_LIMIT, "invitation too long");
        Ok(BASE64URL_NOPAD.encode(&bytes))
    }

    pub fn from_text(text: &str) -> Result<Self> {
        let text = text.trim();
        ensure!(text.len() <= BASE64URL_NOPAD.encode_len(MESSAGE_LIMIT), "invitation too long");
        let bytes = BASE64URL_NOPAD.decode(text.as_bytes()).context("invalid invitation")?;
        let (invitation, tail) = postcard::take_from_bytes::<Self>(&bytes).context("invalid invitation")?;
        let signature = Signature::try_from(tail).context("missing or invalid invitation signature")?;
        let payload = &bytes[..bytes.len() - tail.len()];
        invitation
            .info
            .host
            .id
            .verify(&[DOMAIN, payload].concat(), &signature)
            .context("invalid invitation signature")?;
        invitation.info.validate()?;
        Ok(invitation)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use iroh::EndpointAddr;

    #[test]
    fn a_pass_authenticates_the_hosts_relay_policy() -> Result<()> {
        let key = SecretKey::generate();
        let info = HostInfo { host: EndpointAddr::new(key.public()), relay_traffic: false };
        let mut pass = Invitation { info, secret: SecretKey::generate().to_bytes(), by_pass: true };
        let signed = BASE64URL_NOPAD.decode(pass.to_text(&key)?.as_bytes())?;
        pass.info.relay_traffic = true;
        let mut changed = postcard::to_stdvec(&pass)?;
        changed.extend_from_slice(&signed[signed.len() - Signature::LENGTH..]);
        assert!(Invitation::from_text(&BASE64URL_NOPAD.encode(&changed)).is_err());
        Ok(())
    }
}
