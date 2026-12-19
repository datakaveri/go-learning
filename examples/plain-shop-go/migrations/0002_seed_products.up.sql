-- Starter catalog seed. ON CONFLICT keeps the migration safe if rows already exist.
INSERT INTO products (id, sku, name, price_cents, stock) VALUES
    ('prod-keyboard', 'KB-MECH-01',  'Mechanical Keyboard', 8999, 15),
    ('prod-hub',      'HUB-USBC-01', 'USB-C 7-in-1 Hub',    4500, 25),
    ('prod-mug',      'MUG-CER-01',  'Ceramic Coffee Mug',  1650, 40),
    ('prod-lamp',     'LAMP-DSK-01', 'LED Desk Lamp',       3499, 10)
ON CONFLICT (sku) DO NOTHING;
