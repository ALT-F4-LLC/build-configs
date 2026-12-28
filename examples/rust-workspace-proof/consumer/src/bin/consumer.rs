fn main() {
    assert_eq!(consumer::CONSUMER, producer::PRODUCER);
    println!("{}: consumer", consumer::CONSUMER);
}
