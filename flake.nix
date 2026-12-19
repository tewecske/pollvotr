{
  description = "pollvotr: NixOS module that runs pollvotr as a container next to the goweb single sign-on stack";

  outputs = { self }: {
    nixosModules.default = import ./nix/module.nix;
    nixosModules.pollvotr = self.nixosModules.default;
  };
}
