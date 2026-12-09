fn message() -> &'static str {
    "rust-service-proof"
}

fn main() {
    println!("{}", message());
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reports_the_proof_message() {
        assert_eq!(message(), "rust-service-proof");
    }
}
